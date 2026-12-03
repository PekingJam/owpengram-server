package botapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

type reactionPayload struct {
	Type  string `json:"type"`
	Emoji string `json:"emoji"`
}

// setMessageReaction applies the bot's own reaction. An empty array clears it.
// Only emoji reactions are supported (custom emoji documents are not).
func (h *handler) setMessageReaction(w http.ResponseWriter, r *http.Request, botID int64) {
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
	messageID, err := strconv.Atoi(strings.TrimSpace(values["message_id"]))
	if err != nil || messageID <= 0 || messageID > domain.MaxMessageBoxID {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return
	}
	raw, present := values["reaction"]
	if !present {
		writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
		return
	}
	var payload []reactionPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
		return
	}
	// Bots may set at most one reaction per message.
	if len(payload) > 1 {
		writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
		return
	}
	reactions := make([]domain.MessageReaction, 0, len(payload))
	for _, item := range payload {
		if strings.ToLower(strings.TrimSpace(item.Type)) != "emoji" {
			writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
			return
		}
		emoji := strings.TrimSpace(item.Emoji)
		if emoji == "" {
			writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
			return
		}
		reactions = append(reactions, domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: emoji})
	}
	if _, err := h.gateway.BotAPISetMessageReaction(r.Context(), botID, chatID, messageID, reactions); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}
