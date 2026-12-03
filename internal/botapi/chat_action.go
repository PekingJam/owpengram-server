package botapi

import (
	"net/http"
	"strconv"
	"strings"
)

var botAPIChatActions = map[string]struct{}{
	"typing":            {},
	"upload_photo":      {},
	"record_video":      {},
	"upload_video":      {},
	"record_voice":      {},
	"upload_voice":      {},
	"upload_document":   {},
	"find_location":     {},
	"record_video_note": {},
	"upload_video_note": {},
	"choose_sticker":    {},
}

// sendChatAction relays a transient typing/upload indicator. Nothing is stored
// server-side; the action is fanned out to the peer's live sessions only.
func (h *handler) sendChatAction(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	action := strings.ToLower(strings.TrimSpace(values["action"]))
	if _, ok := botAPIChatActions[action]; !ok {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ACTION_INVALID")
		return
	}
	if err := h.gateway.BotAPISendChatAction(r.Context(), botID, chatID, action); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}
