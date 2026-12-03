package botapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telesrv/internal/domain"
)

func (f *fakeBotAPIGateway) BotAPISendChatAction(_ context.Context, _ int64, chatID int64, action string) error {
	f.chatActionCalled = true
	f.chatActionChatID = chatID
	f.chatAction = action
	return nil
}

func (f *fakeBotAPIGateway) BotAPIForwardMessage(_ context.Context, _ int64, chatID, fromChatID int64, messageID int, silent, noForwards bool, threadID int) (domain.Message, error) {
	f.forwardCalled = true
	f.forwardChatID = chatID
	f.forwardFromChatID = fromChatID
	f.forwardMessageID = messageID
	f.forwardSilent = silent
	f.forwardNoForwards = noForwards
	f.forwardThreadID = threadID
	return f.forwardMessage, nil
}

func (f *fakeBotAPIGateway) BotAPISetMessageReaction(_ context.Context, _ int64, chatID int64, messageID int, reactions []domain.MessageReaction) (bool, error) {
	f.reactionCalled = true
	f.reactionChatID = chatID
	f.reactionMessageID = messageID
	f.reactionItems = append([]domain.MessageReaction(nil), reactions...)
	return true, nil
}

func (f *fakeBotAPIGateway) BotAPISendMediaGroup(_ context.Context, _ int64, chatID int64, items []domain.BotAPIMediaGroupItem, _ bool, _ int) ([]domain.Message, error) {
	f.mediaGroupCalled = true
	f.mediaGroupChatID = chatID
	f.mediaGroupItems = append([]domain.BotAPIMediaGroupItem(nil), items...)
	return f.mediaGroupMessages, nil
}

func newMissingMethodHandler(gateway *fakeBotAPIGateway) (http.Handler, domain.BotProfile) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes(), bots.profile
}

func TestSendChatActionDispatchesTyping(t *testing.T) {
	gateway := &fakeBotAPIGateway{}
	h, profile := newMissingMethodHandler(gateway)

	rec := performBotAPIRequest(t, h, profile, "sendChatAction", `{"chat_id":2001,"action":"typing"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.chatActionCalled || gateway.chatActionChatID != 2001 || gateway.chatAction != "typing" {
		t.Fatalf("chat action = %#v", gateway)
	}
}

func TestSendChatActionRejectsBadInput(t *testing.T) {
	gateway := &fakeBotAPIGateway{}
	h, profile := newMissingMethodHandler(gateway)

	for name, body := range map[string]string{
		"missing chat":   `{"action":"typing"}`,
		"bad action":     `{"chat_id":2001,"action":"dancing"}`,
		"missing action": `{"chat_id":2001}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := performBotAPIRequest(t, h, profile, "sendChatAction", body)
			if rec.Code != http.StatusBadRequest || gateway.chatActionCalled {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestForwardMessagePreservesOptions(t *testing.T) {
	gateway := &fakeBotAPIGateway{forwardMessage: domain.Message{
		ID: 42, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 2001}, Date: 1700000000,
	}}
	h, profile := newMissingMethodHandler(gateway)

	rec := performBotAPIRequest(t, h, profile, "forwardMessage", `{
		"chat_id": 2001,
		"from_chat_id": 2002,
		"message_id": 7,
		"disable_notification": true,
		"protect_content": true,
		"message_thread_id": 3
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.forwardCalled || gateway.forwardChatID != 2001 || gateway.forwardFromChatID != 2002 ||
		gateway.forwardMessageID != 7 || !gateway.forwardSilent || !gateway.forwardNoForwards || gateway.forwardThreadID != 3 {
		t.Fatalf("forward args = %#v", gateway)
	}
	var resp struct {
		OK     bool `json:"ok"`
		Result struct {
			MessageID int `json:"message_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Result.MessageID != 42 {
		t.Fatalf("response=%s", rec.Body.String())
	}
}

func TestForwardMessageRejectsBadInput(t *testing.T) {
	gateway := &fakeBotAPIGateway{}
	h, profile := newMissingMethodHandler(gateway)

	for name, body := range map[string]string{
		"missing chat":    `{"from_chat_id":2002,"message_id":7}`,
		"missing from":    `{"chat_id":2001,"message_id":7}`,
		"missing message": `{"chat_id":2001,"from_chat_id":2002}`,
		"bad message":     `{"chat_id":2001,"from_chat_id":2002,"message_id":"abc"}`,
		"zero message":    `{"chat_id":2001,"from_chat_id":2002,"message_id":0}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := performBotAPIRequest(t, h, profile, "forwardMessage", body)
			if rec.Code != http.StatusBadRequest || gateway.forwardCalled {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestSetMessageReactionAppliesAndClears(t *testing.T) {
	gateway := &fakeBotAPIGateway{}
	h, profile := newMissingMethodHandler(gateway)

	rec := performBotAPIRequest(t, h, profile, "setMessageReaction", `{
		"chat_id": 2001,
		"message_id": 15,
		"reaction": [{"type":"emoji","emoji":"👍"}]
	}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.reactionCalled || gateway.reactionChatID != 2001 || gateway.reactionMessageID != 15 ||
		len(gateway.reactionItems) != 1 || gateway.reactionItems[0].Type != domain.MessageReactionEmoji ||
		gateway.reactionItems[0].Emoticon != "👍" {
		t.Fatalf("reaction args = %#v", gateway)
	}

	gateway.reactionItems = nil
	rec = performBotAPIRequest(t, h, profile, "setMessageReaction", `{
		"chat_id": 2001,
		"message_id": 15,
		"reaction": []
	}`)
	if rec.Code != http.StatusOK || len(gateway.reactionItems) != 0 {
		t.Fatalf("clear status=%d body=%s items=%#v", rec.Code, rec.Body.String(), gateway.reactionItems)
	}
}

func TestSetMessageReactionRejectsBadInput(t *testing.T) {
	gateway := &fakeBotAPIGateway{}
	h, profile := newMissingMethodHandler(gateway)

	for name, body := range map[string]string{
		"missing reaction": `{"chat_id":2001,"message_id":15}`,
		"custom emoji":     `{"chat_id":2001,"message_id":15,"reaction":[{"type":"custom_emoji","emoji":"👍"}]}`,
		"empty emoji":      `{"chat_id":2001,"message_id":15,"reaction":[{"type":"emoji","emoji":""}]}`,
		"too many":         `{"chat_id":2001,"message_id":15,"reaction":[{"type":"emoji","emoji":"👍"},{"type":"emoji","emoji":"🔥"}]}`,
		"bad message":      `{"chat_id":2001,"message_id":0,"reaction":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := performBotAPIRequest(t, h, profile, "setMessageReaction", body)
			if rec.Code != http.StatusBadRequest || gateway.reactionCalled {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestSendMediaGroupParsesMediaArray(t *testing.T) {
	photoID := encodeBotAPIFileID("photo:7001:m")
	videoID := encodeBotAPIFileID("doc:7002")
	gateway := &fakeBotAPIGateway{mediaGroupMessages: []domain.Message{
		{ID: 1, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 2001}, GroupedID: 777, Date: 1},
		{ID: 2, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 2001}, GroupedID: 777, Date: 1},
	}}
	h, profile := newMissingMethodHandler(gateway)

	body, _ := json.Marshal(map[string]any{
		"chat_id": 2001,
		"media": []map[string]any{
			{"type": "photo", "media": photoID, "caption": "one"},
			{"type": "video", "media": videoID},
		},
	})
	rec := performBotAPIRequest(t, h, profile, "sendMediaGroup", string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.mediaGroupCalled || gateway.mediaGroupChatID != 2001 || len(gateway.mediaGroupItems) != 2 {
		t.Fatalf("media group args = %#v", gateway)
	}
	first, second := gateway.mediaGroupItems[0], gateway.mediaGroupItems[1]
	if first.Kind != "photo" || first.Caption != "one" || first.File.LocationKey == "" {
		t.Fatalf("first item = %#v", first)
	}
	if second.Kind != "video" || second.Caption != "" || second.File.LocationKey == "" {
		t.Fatalf("second item = %#v", second)
	}
	var resp struct {
		OK     bool `json:"ok"`
		Result []struct {
			MessageID    int    `json:"message_id"`
			MediaGroupID string `json:"media_group_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || len(resp.Result) != 2 || resp.Result[1].MessageID != 2 || resp.Result[0].MediaGroupID != "777" {
		t.Fatalf("response=%s", rec.Body.String())
	}
}

func TestSendMediaGroupRejectsBadInput(t *testing.T) {
	photoID := encodeBotAPIFileID("photo:7001:m")
	gateway := &fakeBotAPIGateway{}
	h, profile := newMissingMethodHandler(gateway)

	items := func(n int) []map[string]any {
		out := make([]map[string]any, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, map[string]any{"type": "photo", "media": photoID})
		}
		return out
	}
	tooFew, _ := json.Marshal(map[string]any{"chat_id": 2001, "media": items(1)})
	tooMany, _ := json.Marshal(map[string]any{"chat_id": 2001, "media": items(11)})
	badType, _ := json.Marshal(map[string]any{"chat_id": 2001, "media": []map[string]any{
		{"type": "photo", "media": photoID}, {"type": "audio", "media": photoID},
	}})
	noMedia, _ := json.Marshal(map[string]any{"chat_id": 2001, "media": []map[string]any{
		{"type": "photo", "media": photoID}, {"type": "video", "media": ""},
	}})
	noChat, _ := json.Marshal(map[string]any{"media": items(2)})

	for name, body := range map[string]string{
		"too few":      string(tooFew),
		"too many":     string(tooMany),
		"bad type":     string(badType),
		"empty media":  string(noMedia),
		"missing chat": string(noChat),
	} {
		t.Run(name, func(t *testing.T) {
			rec := performBotAPIRequest(t, h, profile, "sendMediaGroup", body)
			if rec.Code != http.StatusBadRequest || gateway.mediaGroupCalled {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

// fake gateway must satisfy the extended interface at compile time.
var _ GatewayService = (*fakeBotAPIGateway)(nil)

// The Bot API allows a media group to be uploaded as multipart/form-data with
// the files referenced through attach://<field>; clients such as
// python-telegram-bot always upload albums this way.
func TestSendMediaGroupAcceptsMultipartAttachments(t *testing.T) {
	gateway := &fakeBotAPIGateway{mediaGroupMessages: []domain.Message{
		{ID: 1, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 2001}, GroupedID: 42, Date: 1},
		{ID: 2, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 2001}, GroupedID: 42, Date: 1},
	}}
	h, profile := newMissingMethodHandler(gateway)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", "2001")
	_ = mw.WriteField("media", `[{"type":"photo","media":"attach://p1"},{"type":"photo","media":"attach://p2","caption":"two"}]`)
	for _, field := range []string{"p1", "p2"} {
		fw, err := mw.CreateFormFile(field, field+".jpg")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := fw.Write([]byte{0xff, 0xd8, 0xff, 0xe0}); err != nil {
			t.Fatalf("write part: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost,
		"/bot"+domain.FormatBotToken(profile.BotUserID, profile.TokenSecret)+"/sendMediaGroup", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(gateway.mediaGroupItems) != 2 {
		t.Fatalf("items = %d, want 2", len(gateway.mediaGroupItems))
	}
	if len(gateway.mediaGroupItems[0].File.Bytes) == 0 || len(gateway.mediaGroupItems[1].File.Bytes) == 0 {
		t.Fatalf("attached bytes were not resolved: %#v", gateway.mediaGroupItems)
	}
	if gateway.mediaGroupItems[1].Caption != "two" {
		t.Fatalf("caption = %q", gateway.mediaGroupItems[1].Caption)
	}
}
