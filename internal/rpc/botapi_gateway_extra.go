package rpc

import (
	"context"
	"errors"
	"strings"

	"github.com/owpengram/owpengram-td/tg"

	"telesrv/internal/domain"
)

// botAPIChatAction maps a Bot API sendChatAction verb to the MTProto typing
// action. Unknown verbs return nil so the HTTP boundary rejects them with
// CHAT_ACTION_INVALID before anything reaches a session.
func botAPIChatAction(action string) tg.SendMessageActionClass {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "typing":
		return &tg.SendMessageTypingAction{}
	case "upload_photo":
		return &tg.SendMessageUploadPhotoAction{}
	case "record_video":
		return &tg.SendMessageRecordVideoAction{}
	case "upload_video":
		return &tg.SendMessageUploadVideoAction{}
	case "record_voice":
		return &tg.SendMessageRecordAudioAction{}
	case "upload_voice":
		return &tg.SendMessageUploadAudioAction{}
	case "upload_document":
		return &tg.SendMessageUploadDocumentAction{}
	case "find_location":
		return &tg.SendMessageGeoLocationAction{}
	case "record_video_note":
		return &tg.SendMessageRecordRoundAction{}
	case "upload_video_note":
		return &tg.SendMessageUploadRoundAction{}
	case "choose_sticker":
		return &tg.SendMessageChooseStickerAction{}
	default:
		return nil
	}
}

// BotAPISendChatAction forwards one transient typing/upload indicator to the
// peer. Nothing is persisted: a private chat receives updateUserTyping from the
// bot user, a channel receives updateChannelUserTyping through the ordinary
// viewer fan-out path.
func (r *Router) BotAPISendChatAction(ctx context.Context, botID, chatID int64, action string) error {
	if r == nil || botID == 0 {
		return errors.New("BOT_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	wire := botAPIChatAction(action)
	if wire == nil {
		return errors.New("CHAT_ACTION_INVALID")
	}
	date := int(r.clock.Now().Unix())
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return errors.New("CHAT_ID_INVALID")
		}
		view, err := r.deps.Channels.ResolveChannel(ctx, botID, peer.ID)
		if err != nil || view.Channel.ID == 0 {
			return errors.New("CHAT_ID_INVALID")
		}
		updates := &tg.Updates{
			Updates: []tg.UpdateClass{&tg.UpdateChannelUserTyping{
				ChannelID: peer.ID,
				FromID:    &tg.PeerUser{UserID: botID},
				Action:    wire,
			}},
			Date: date,
		}
		r.pushChannelViewerUpdates(ctx, 0, peer.ID, nil, func(int64) *tg.Updates {
			return updates
		})
		return nil
	}
	if r.deps.Users != nil && peer.ID != botID {
		if _, found, err := r.deps.Users.ByID(ctx, botID, peer.ID); err != nil {
			return err
		} else if !found {
			return errors.New("CHAT_ID_INVALID")
		}
	}
	r.pushTypingUpdate(ctx, peer.ID, &tg.UpdateShort{
		Update: &tg.UpdateUserTyping{UserID: botID, Action: wire},
		Date:   date,
	})
	return nil
}

// BotAPIForwardMessage re-sends one existing message into chatID while keeping
// the original forward header (author + date, channel post id where known).
// The source is resolved in the bot's own box for user peers and through the
// channel read model for channel peers.
func (r *Router) BotAPIForwardMessage(ctx context.Context, botID, chatID, fromChatID int64, messageID int, silent, noForwards bool, threadID int) (domain.Message, error) {
	if r == nil || botID == 0 {
		return domain.Message{}, errors.New("BOT_INVALID")
	}
	to, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	from, ok := botAPIPeerFromChatID(fromChatID)
	if !ok {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	if messageID <= 0 || messageID > domain.MaxMessageBoxID {
		return domain.Message{}, errors.New("MESSAGE_ID_INVALID")
	}
	body, entities, media, forward, err := r.botAPIForwardSource(ctx, botID, from, messageID)
	if err != nil {
		return domain.Message{}, err
	}
	var reply *domain.MessageReply
	if threadID > 0 {
		if to.Type != domain.PeerTypeChannel {
			return domain.Message{}, errors.New("MESSAGE_THREAD_INVALID")
		}
		if threadID > domain.MaxMessageBoxID {
			return domain.Message{}, errors.New("MESSAGE_THREAD_INVALID")
		}
		reply = &domain.MessageReply{Peer: to, TopMessageID: threadID, ForumTopic: true}
	}
	if to.Type == domain.PeerTypeChannel {
		return r.botAPISendChannelPayload(ctx, botID, to.ID, body, entities, media, nil, forward, nil, silent, noForwards, reply, 0)
	}
	if r.deps.Messages == nil {
		return domain.Message{}, errors.New("BOT_INVALID")
	}
	if r.deps.Users != nil && to.ID != botID {
		if _, found, err := r.deps.Users.ByID(ctx, botID, to.ID); err != nil {
			return domain.Message{}, err
		} else if !found {
			return domain.Message{}, errors.New("CHAT_ID_INVALID")
		}
	}
	res, err := r.deps.Messages.SendPrivateText(ctx, botID, domain.SendPrivateTextRequest{
		SenderUserID:    botID,
		RecipientUserID: to.ID,
		RandomID:        randomNonZeroInt64(),
		Message:         body,
		Entities:        append([]domain.MessageEntity(nil), entities...),
		Media:           media,
		Silent:          silent,
		NoForwards:      noForwards,
		ReplyTo:         reply,
		Forward:         forward,
		Date:            int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.Message{}, messageForwardErr(err)
	}
	return res.SenderMessage, nil
}

// botAPIForwardSource loads one source message and derives its forward header.
// Existing forward headers are preserved so re-forwarding keeps the original
// author instead of attributing the message to the current chat.
func (r *Router) botAPIForwardSource(ctx context.Context, botID int64, from domain.Peer, messageID int) (string, []domain.MessageEntity, *domain.MessageMedia, *domain.MessageForward, error) {
	switch from.Type {
	case domain.PeerTypeUser:
		if r.deps.Messages == nil {
			return "", nil, nil, nil, errors.New("BOT_INVALID")
		}
		msg, found, err := r.lookupOwnerMessage(ctx, botID, messageID)
		if err != nil {
			return "", nil, nil, nil, err
		}
		if !found || msg.Peer != from || msg.Deleted {
			return "", nil, nil, nil, errors.New("MESSAGE_ID_INVALID")
		}
		if msg.NoForwards {
			return "", nil, nil, nil, errors.New("CHAT_FORWARDS_RESTRICTED")
		}
		if msg.Body == "" && msg.Media.IsZero() {
			return "", nil, nil, nil, errors.New("MESSAGE_ID_INVALID")
		}
		forward := cloneDomainMessageForward(msg.Forward)
		if forward == nil {
			forward = &domain.MessageForward{From: msg.From, Date: msg.Date}
		}
		return msg.Body, append([]domain.MessageEntity(nil), msg.Entities...), msg.Media, forward, nil
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return "", nil, nil, nil, errors.New("CHAT_ID_INVALID")
		}
		history, err := r.deps.Channels.GetMessages(ctx, botID, from.ID, []int{messageID})
		if err != nil {
			return "", nil, nil, nil, errors.New("MESSAGE_ID_INVALID")
		}
		var msg domain.ChannelMessage
		found := false
		for _, item := range history.Messages {
			if item.ID == messageID {
				msg, found = item, true
				break
			}
		}
		if !found || msg.Deleted {
			return "", nil, nil, nil, errors.New("MESSAGE_ID_INVALID")
		}
		if msg.NoForwards || history.Channel.NoForwards {
			return "", nil, nil, nil, errors.New("CHAT_FORWARDS_RESTRICTED")
		}
		if msg.Action != nil || (msg.Body == "" && msg.Media.IsZero()) {
			return "", nil, nil, nil, errors.New("MESSAGE_ID_INVALID")
		}
		forward := cloneDomainMessageForward(msg.Forward)
		if forward == nil {
			author := msg.From
			if author.ID == 0 && msg.SenderUserID != 0 {
				author = domain.Peer{Type: domain.PeerTypeUser, ID: msg.SenderUserID}
			}
			if msg.Post {
				author = domain.Peer{Type: domain.PeerTypeChannel, ID: msg.ChannelID}
			}
			forward = &domain.MessageForward{From: author, Date: msg.Date}
			if author.Type == domain.PeerTypeChannel {
				forward.ChannelPost = msg.ID
			}
		}
		return msg.Body, append([]domain.MessageEntity(nil), msg.Entities...), msg.Media, forward, nil
	default:
		return "", nil, nil, nil, errors.New("CHAT_ID_INVALID")
	}
}

// BotAPISetMessageReaction applies or clears (empty slice) the bot's own
// reaction on one message and pushes the resulting reaction update to both
// sides exactly like messages.sendReaction does.
func (r *Router) BotAPISetMessageReaction(ctx context.Context, botID, chatID int64, messageID int, reactions []domain.MessageReaction) (bool, error) {
	if r == nil || botID == 0 {
		return false, errors.New("BOT_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return false, errors.New("CHAT_ID_INVALID")
	}
	if messageID <= 0 || messageID > domain.MaxMessageBoxID {
		return false, errors.New("MESSAGE_ID_INVALID")
	}
	perUserMax := domain.MessageReactionsUserMax(false)
	reactions = append([]domain.MessageReaction(nil), reactions...)
	date := int(r.clock.Now().Unix())
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return false, errors.New("CHAT_ID_INVALID")
		}
		res, err := r.deps.Channels.SetMessageReactions(ctx, botID, domain.SetChannelMessageReactionsRequest{
			UserID:              botID,
			ChannelID:           peer.ID,
			MessageID:           messageID,
			Reactions:           reactions,
			Big:                 true,
			AddToRecent:         true,
			Date:                date,
			ReactionsPerUserMax: perUserMax,
		})
		if err != nil {
			return false, channelReactionErr(err)
		}
		ids := []int{res.Message.ID}
		r.pushChannelViewerUpdates(ctx, botID, res.Channel.ID, []int64{botID, res.Message.SenderUserID}, func(viewerUserID int64) *tg.Updates {
			return r.channelReactionsViewerUpdates(ctx, botID, viewerUserID, res, ids)
		})
		return true, nil
	}
	if r.deps.Messages == nil {
		return false, errors.New("BOT_INVALID")
	}
	res, err := r.deps.Messages.SetMessageReactions(ctx, botID, domain.SetPrivateMessageReactionsRequest{
		UserID:              botID,
		Peer:                peer,
		MessageID:           messageID,
		Reactions:           reactions,
		Big:                 true,
		AddToRecent:         true,
		Date:                date,
		ReactionsPerUserMax: perUserMax,
	})
	if err != nil {
		return false, messageReactionErr(err)
	}
	updates := r.privateMessageReactionsUpdates(ctx, botID, peer, res)
	r.pushUserUpdates(ctx, botID, updates)
	for _, msg := range res.Messages {
		if msg.OwnerUserID == 0 || msg.OwnerUserID == botID {
			continue
		}
		r.pushUserUpdates(ctx, msg.OwnerUserID, r.privateMessageReactionsUpdates(ctx, msg.OwnerUserID, msg.Peer, res))
	}
	return true, nil
}

// BotAPISendMediaGroup sends 2..10 already validated media items as one album.
// Every item becomes its own durable message sharing one non-zero GroupedID and
// its own random_id, mirroring messages.sendMultiMedia grouping.
func (r *Router) BotAPISendMediaGroup(ctx context.Context, botID, chatID int64, items []domain.BotAPIMediaGroupItem, silent bool, replyToMessageID int) ([]domain.Message, error) {
	if r == nil || r.deps.Files == nil || botID == 0 {
		return nil, errors.New("BOT_INVALID")
	}
	if len(items) < 2 || len(items) > 10 {
		return nil, errors.New("MEDIA_GROUP_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return nil, errors.New("CHAT_ID_INVALID")
	}
	if peer.Type == domain.PeerTypeChannel && r.deps.Channels == nil {
		return nil, errors.New("CHAT_ID_INVALID")
	}
	if peer.Type == domain.PeerTypeUser && r.deps.Messages == nil {
		return nil, errors.New("BOT_INVALID")
	}
	if peer.Type == domain.PeerTypeUser && r.deps.Users != nil && peer.ID != botID {
		if _, found, err := r.deps.Users.ByID(ctx, botID, peer.ID); err != nil {
			return nil, err
		} else if !found {
			return nil, errors.New("CHAT_ID_INVALID")
		}
	}
	var reply *domain.MessageReply
	if replyToMessageID != 0 {
		if replyToMessageID < 0 || replyToMessageID > domain.MaxMessageBoxID {
			return nil, errors.New("REPLY_MESSAGE_ID_INVALID")
		}
		reply = &domain.MessageReply{Peer: peer, MessageID: replyToMessageID}
	}
	groupedID := randomNonZeroInt64()
	out := make([]domain.Message, 0, len(items))
	for _, item := range items {
		media, err := r.botAPIMediaGroupFile(ctx, botID, item)
		if err != nil {
			return nil, err
		}
		if peer.Type == domain.PeerTypeChannel {
			msg, err := r.botAPISendChannelPayload(ctx, botID, peer.ID, item.Caption, item.Entities, media, nil, nil, nil, silent, false, reply, groupedID)
			if err != nil {
				return nil, err
			}
			out = append(out, msg)
			continue
		}
		res, err := r.deps.Messages.SendPrivateText(ctx, botID, domain.SendPrivateTextRequest{
			SenderUserID:    botID,
			RecipientUserID: peer.ID,
			RandomID:        randomNonZeroInt64(),
			Message:         item.Caption,
			Entities:        append([]domain.MessageEntity(nil), item.Entities...),
			Media:           media,
			Silent:          silent,
			ReplyTo:         reply,
			GroupedID:       groupedID,
			Date:            int(r.clock.Now().Unix()),
		})
		if err != nil {
			return nil, err
		}
		out = append(out, res.SenderMessage)
	}
	return out, nil
}

func (r *Router) botAPIMediaGroupFile(ctx context.Context, botID int64, item domain.BotAPIMediaGroupItem) (*domain.MessageMedia, error) {
	if item.Kind == "photo" {
		return r.botAPIMedia(ctx, botID, "photo", item.File.LocationKey, item.File.RemoteURL, item.File.FileName, item.File.MimeType, item.File.Bytes)
	}
	return r.botAPIDocumentMedia(ctx, botID, item.Kind, item.File)
}
