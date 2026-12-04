// Package pushfcm 实现 Firebase Cloud Messaging 的「唤醒推送」：
// 当某个用户的 update 事件在他离线时写入 outbox，服务端给他的 Android 设备
// 发一条不含消息内容的 data 消息（{"wake":"1"}），让客户端连上来自己拉取
// difference 并走正常的通知流程。
//
// 之所以只发唤醒、不发明文/加密的消息负载：本服务器同时服务 Web/Desktop，
// 通知正文由客户端同步后统一生成，能天然避免「推送与已读状态不一致」导致的
// 重复/过期通知，也不需要把私钥体系复制到推送链路上。
package pushfcm

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

const (
	defaultTokenURI  = "https://oauth2.googleapis.com/token"
	fcmScope         = "https://www.googleapis.com/auth/firebase.messaging"
	fcmEndpoint      = "https://fcm.googleapis.com/v1/projects/%s/messages:send"
	minWakeInterval  = 20 * time.Second
	maxWakeFanout    = 8
	schemaCreateStmt = `CREATE TABLE IF NOT EXISTS fcm_device_tokens (
		token text PRIMARY KEY,
		user_id bigint NOT NULL,
		secret bytea,
		updated_at timestamptz NOT NULL DEFAULT now()
	)`
	schemaIndexStmt = `CREATE INDEX IF NOT EXISTS fcm_device_tokens_user_idx ON fcm_device_tokens (user_id)`
)

// Config 描述服务账号凭据的来源。CredentialsFile 为空表示关闭外部推送。
type Config struct {
	CredentialsFile string
}

type credentials struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

type device struct {
	Token string
}

// Notifier 负责 OAuth2 断言换取 access token，并以高优先级 data 消息唤醒设备。
// 并发安全；未配置凭据时所有方法都是 no-op（Enabled() 为 false）。
type Notifier struct {
	projectID   string
	clientEmail string
	privateKey  *rsa.PrivateKey
	tokenURI    string
	db          *pgxpool.Pool
	http        *http.Client
	log         *zap.Logger

	mu        sync.Mutex
	access    string
	accessExp time.Time
	lastWake  map[int64]time.Time
}

// New 读取服务账号 JSON 并返回 Notifier。path 为空返回 (nil, nil)，表示禁用。
func New(path string, db *pgxpool.Pool, log *zap.Logger) (*Notifier, error) {
	if path == "" {
		return nil, nil
	}
	if log == nil {
		log = zap.NewNop()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read fcm credentials: %w", err)
	}
	var creds credentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, fmt.Errorf("parse fcm credentials: %w", err)
	}
	if creds.ProjectID == "" || creds.ClientEmail == "" || creds.PrivateKey == "" {
		return nil, fmt.Errorf("fcm credentials missing project_id/client_email/private_key")
	}
	block, _ := pem.Decode([]byte(creds.PrivateKey))
	if block == nil {
		return nil, fmt.Errorf("fcm credentials private_key is not PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("fcm credentials private_key is not RSA")
		}
		key = rk
	} else if rk, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
		key = rk
	} else {
		return nil, fmt.Errorf("parse fcm private key: %v", err)
	}
	tokenURI := creds.TokenURI
	if tokenURI == "" {
		tokenURI = defaultTokenURI
	}
	return &Notifier{
		projectID:   creds.ProjectID,
		clientEmail: creds.ClientEmail,
		privateKey:  key,
		tokenURI:    tokenURI,
		db:          db,
		http:        &http.Client{Timeout: 15 * time.Second},
		log:         log,
		lastWake:    make(map[int64]time.Time),
	}, nil
}

// EnsureSchema 建表（幂等）。
func (n *Notifier) EnsureSchema(ctx context.Context) error {
	if n == nil || n.db == nil {
		return nil
	}
	if _, err := n.db.Exec(ctx, schemaCreateStmt); err != nil {
		return fmt.Errorf("create fcm_device_tokens: %w", err)
	}
	if _, err := n.db.Exec(ctx, schemaIndexStmt); err != nil {
		return fmt.Errorf("index fcm_device_tokens: %w", err)
	}
	return nil
}

// SaveToken 记录 account.registerDevice(token_type=2) 上报的 FCM token。
func (n *Notifier) SaveToken(ctx context.Context, userID int64, token string, secret []byte) error {
	if n == nil || n.db == nil || userID == 0 || token == "" {
		return nil
	}
	if len(token) > 4096 {
		return nil
	}
	_, err := n.db.Exec(ctx,
		`INSERT INTO fcm_device_tokens (token, user_id, secret, updated_at) VALUES ($1,$2,$3,now())
		 ON CONFLICT (token) DO UPDATE SET user_id = EXCLUDED.user_id, secret = EXCLUDED.secret, updated_at = now()`,
		token, userID, secret)
	return err
}

// DeleteToken 处理 account.unregisterDevice。
func (n *Notifier) DeleteToken(ctx context.Context, token string) error {
	if n == nil || n.db == nil || token == "" {
		return nil
	}
	_, err := n.db.Exec(ctx, `DELETE FROM fcm_device_tokens WHERE token = $1`, token)
	return err
}

// Wake 给用户所有已登记设备发一条唤醒推送。命中节流窗口时直接返回。
func (n *Notifier) Wake(userID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	n.wake(ctx, userID)
}

func (n *Notifier) wake(ctx context.Context, userID int64) {
	if n == nil || n.db == nil || userID == 0 {
		return
	}
	if !n.allowWake(userID) {
		return
	}
	rows, err := n.db.Query(ctx, `SELECT token FROM fcm_device_tokens WHERE user_id = $1 LIMIT `+strconv.Itoa(maxWakeFanout), userID)
	if err != nil {
		n.log.Warn("fcm list tokens", zap.Int64("user_id", userID), zap.Error(err))
		return
	}
	var tokens []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err == nil && t != "" {
			tokens = append(tokens, t)
		}
	}
	rows.Close()
	if len(tokens) == 0 {
		return
	}
	access, err := n.accessToken(ctx)
	if err != nil {
		n.log.Warn("fcm access token", zap.Error(err))
		return
	}
	for _, tok := range tokens {
		if err := n.sendWake(ctx, access, tok); err != nil {
			n.log.Warn("fcm send", zap.Int64("user_id", userID), zap.Error(err))
		}
	}
	n.log.Info("fcm wake sent", zap.Int64("user_id", userID), zap.Int("devices", len(tokens)))
}

// RunWatch 轮询「最近产生过新消息事件」的用户，在没有任何活跃连接时发唤醒推送。
// 该路径不依赖消息投递内部实现（不同 update 走不同 fanout），只依赖可观测的
// user_update_events + SessionManager.IsUserOnline。
func (n *Notifier) RunWatch(ctx context.Context, isOnline func(userID int64) bool, interval time.Duration) {
	if n == nil || n.db == nil {
		return
	}
	if interval <= 0 {
		interval = 10 * time.Second
	}
	last := make(map[int64]int)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		rows, err := n.db.Query(ctx, `SELECT user_id, MAX(pts) FROM user_update_events
			WHERE event_type = 'new_message' AND created_at > now() - interval '3 minutes'
			GROUP BY user_id`)
		if err != nil {
			n.log.Warn("fcm watch query", zap.Error(err))
			continue
		}
		type hit struct {
			userID int64
			pts    int
		}
		var hits []hit
		for rows.Next() {
			var h hit
			if err := rows.Scan(&h.userID, &h.pts); err == nil {
				hits = append(hits, h)
			}
		}
		rows.Close()
		for _, h := range hits {
			if prev, ok := last[h.userID]; ok && h.pts <= prev {
				continue
			}
			last[h.userID] = h.pts
			if isOnline != nil && isOnline(h.userID) {
				continue
			}
			n.Wake(h.userID)
		}
		if len(last) > 20000 {
			last = make(map[int64]int)
		}
	}
}

func (n *Notifier) allowWake(userID int64) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	last, ok := n.lastWake[userID]
	now := time.Now()
	if ok && now.Sub(last) < minWakeInterval {
		return false
	}
	if len(n.lastWake) > 10000 {
		for id, t := range n.lastWake {
			if now.Sub(t) > 10*time.Minute {
				delete(n.lastWake, id)
			}
		}
	}
	n.lastWake[userID] = now
	return true
}

func (n *Notifier) sendWake(ctx context.Context, access, token string) error {
	body := map[string]any{
		"message": map[string]any{
			"token":   token,
			"data":    map[string]string{"wake": "1"},
			"android": map[string]any{"priority": "high"},
		},
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf(fcmEndpoint, n.projectID), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	// UNREGISTERED / NOT_FOUND 说明 token 已失效，清掉避免每次都重试。
	if resp.StatusCode == http.StatusNotFound || bytes.Contains(payload, []byte("UNREGISTERED")) {
		_, _ = n.db.Exec(ctx, `DELETE FROM fcm_device_tokens WHERE token = $1`, token)
	}
	return fmt.Errorf("fcm status %d: %s", resp.StatusCode, string(payload))
}

// accessToken 用服务账号私钥签发 JWT 换 OAuth2 access token，缓存到过期前 60s。
func (n *Notifier) accessToken(ctx context.Context) (string, error) {
	n.mu.Lock()
	if n.access != "" && time.Now().Before(n.accessExp) {
		tok := n.access
		n.mu.Unlock()
		return tok, nil
	}
	n.mu.Unlock()

	now := time.Now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := map[string]any{
		"iss":   n.clientEmail,
		"scope": fcmScope,
		"aud":   n.tokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	}
	claimsJSON, _ := json.Marshal(claims)
	signingInput := header + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, n.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign jwt: %w", err)
	}
	assertion := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	form := "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer&assertion=" + assertion
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.tokenURI, bytes.NewBufferString(form))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := n.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint status %d: %s", resp.StatusCode, string(raw))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("bad token response")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 50 * time.Minute
	}
	n.mu.Lock()
	n.access = out.AccessToken
	n.accessExp = now.Add(ttl - time.Minute)
	n.mu.Unlock()
	return out.AccessToken, nil
}
