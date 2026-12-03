package botapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

type mediaGroupItemPayload struct {
	Type      string `json:"type"`
	Media     string `json:"media"`
	Caption   string `json:"caption"`
	ParseMode string `json:"parse_mode"`
}

type mediaGroupPayload struct {
	ChatID              json.RawMessage         `json:"chat_id"`
	Media               []mediaGroupItemPayload `json:"media"`
	DisableNotification bool                    `json:"disable_notification"`
	ReplyToMessageID    int                     `json:"reply_to_message_id"`
	MessageThreadID     int                     `json:"message_thread_id"`
}

// sendMediaGroup parses the raw JSON body because the shared form decoder
// flattens arrays into a single string and would lose the per-item media list.
func (h *handler) sendMediaGroup(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_GROUP_INVALID")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBotAPIRequestBytes))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	var body mediaGroupPayload
	if err := json.Unmarshal(raw, &body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, ok := parseBotAPIChatID(body.ChatID)
	if !ok || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	if len(body.Media) < 2 || len(body.Media) > 10 {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_GROUP_INVALID")
		return
	}
	if body.MessageThreadID < 0 || body.MessageThreadID > domain.MaxMessageBoxID {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_THREAD_INVALID")
		return
	}
	items := make([]domain.BotAPIMediaGroupItem, 0, len(body.Media))
	for _, item := range body.Media {
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		switch kind {
		case "photo", "video", "document":
		default:
			writeAPIError(w, http.StatusBadRequest, "MEDIA_GROUP_INVALID")
			return
		}
		media := strings.TrimSpace(item.Media)
		if media == "" || strings.HasPrefix(media, "attach://") {
			writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
			return
		}
		file, ok := botAPIFileInput(media, nil, "", nil)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
			return
		}
		caption, entities, err := botAPIFormattedTextRaw(item.Caption, item.ParseMode, "", domain.MaxEphemeralCaptionLength, false)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		items = append(items, domain.BotAPIMediaGroupItem{
			Kind: kind, File: file, Caption: caption, Entities: entities,
		})
	}
	messages, err := h.gateway.BotAPISendMediaGroup(
		r.Context(), botID, chatID, items,
		body.DisableNotification, body.ReplyToMessageID,
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := []domain.User(nil)
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users = append(users, self)
	}
	result := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		result = append(result, apiMessage(message, users))
	}
	writeAPIOK(w, result)
}

// parseBotAPIChatID accepts both the numeric and the string spellings the Bot
// API allows for chat_id in a JSON body.
func parseBotAPIChatID(raw json.RawMessage) (int64, bool) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		id, err := strconv.ParseInt(strings.TrimSpace(asString), 10, 64)
		return id, err == nil
	}
	var asNumber json.Number
	if err := json.Unmarshal(raw, &asNumber); err == nil {
		id, err := strconv.ParseInt(asNumber.String(), 10, 64)
		return id, err == nil
	}
	return 0, false
}
