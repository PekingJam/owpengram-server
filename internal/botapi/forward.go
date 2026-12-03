package botapi

import (
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

// forwardMessage re-sends an existing message. protect_content maps to the
// no-forwards bit on the new message; message_thread_id is only meaningful for
// channel targets and is rejected for private chats.
func (h *handler) forwardMessage(w http.ResponseWriter, r *http.Request, botID int64) {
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
	fromChatID, err := strconv.ParseInt(strings.TrimSpace(values["from_chat_id"]), 10, 64)
	if err != nil || fromChatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	messageID, err := strconv.Atoi(strings.TrimSpace(values["message_id"]))
	if err != nil || messageID <= 0 || messageID > domain.MaxMessageBoxID {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return
	}
	threadID := apiInt(values["message_thread_id"], 0)
	if threadID < 0 || threadID > domain.MaxMessageBoxID {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_THREAD_INVALID")
		return
	}
	msg, err := h.gateway.BotAPIForwardMessage(
		r.Context(), botID, chatID, fromChatID, messageID,
		apiBool(values["disable_notification"]), apiBool(values["protect_content"]), threadID,
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := []domain.User(nil)
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users = append(users, self)
	}
	writeAPIOK(w, apiMessage(msg, users))
}
