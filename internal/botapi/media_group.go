package botapi

import (
	"encoding/json"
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

// sendMediaGroup handles both spellings the Bot API allows: a JSON body with a
// "media" array, and multipart/form-data where the files are attached as
// attach://<field> and referenced from the same JSON array. The shared form
// decoder already serializes the array back to JSON for us, so only the
// per-item resolution differs.
func (h *handler) sendMediaGroup(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, files, err := requestValuesWithFiles(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	var media []mediaGroupItemPayload
	if err := json.Unmarshal([]byte(values["media"]), &media); err != nil {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_GROUP_INVALID")
		return
	}
	if len(media) < 2 || len(media) > 10 {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_GROUP_INVALID")
		return
	}
	threadID := apiInt(values["message_thread_id"], 0)
	if threadID < 0 || threadID > domain.MaxMessageBoxID {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_THREAD_INVALID")
		return
	}
	items := make([]domain.BotAPIMediaGroupItem, 0, len(media))
	for _, item := range media {
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		switch kind {
		case "photo", "video", "document":
		default:
			writeAPIError(w, http.StatusBadRequest, "MEDIA_GROUP_INVALID")
			return
		}
		file, ok := botAPIFileInput(strings.TrimSpace(item.Media), files, "", values)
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
		strings.EqualFold(values["disable_notification"], "true"),
		apiInt(values["reply_to_message_id"], 0),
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
