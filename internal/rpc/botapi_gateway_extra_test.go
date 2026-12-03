package rpc

import (
	"testing"

	"telesrv/internal/domain"
)

func TestBotAPIForwardPrivateMessageKeepsAuthor(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, true)
	sent, err := fixture.messages.SendPrivateText(fixture.ctx, fixture.owner.ID, domain.SendPrivateTextRequest{
		SenderUserID: fixture.owner.ID, RecipientUserID: fixture.bot.ID,
		RandomID: 91001, Message: "forward me", Date: 300,
	})
	if err != nil {
		t.Fatalf("SendPrivateText: %v", err)
	}
	forwarded, err := fixture.router.BotAPIForwardMessage(fixture.ctx, fixture.bot.ID, fixture.bot.ID, fixture.owner.ID, sent.RecipientMessage.ID, false, false, 0)
	if err != nil {
		t.Fatalf("BotAPIForwardMessage: %v", err)
	}
	if forwarded.ID == 0 || forwarded.Peer != (domain.Peer{Type: domain.PeerTypeUser, ID: fixture.bot.ID}) {
		t.Fatalf("forwarded = %+v", forwarded)
	}
	if forwarded.Body != "forward me" {
		t.Fatalf("forwarded body = %q", forwarded.Body)
	}
	if forwarded.Forward == nil || forwarded.Forward.From != (domain.Peer{Type: domain.PeerTypeUser, ID: fixture.owner.ID}) || forwarded.Forward.Date != 300 {
		t.Fatalf("forward header = %+v", forwarded.Forward)
	}
}

func TestBotAPIForwardChannelPostToPrivateChat(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, true)
	post, err := fixture.channels.SendMessage(fixture.ctx, fixture.owner.ID, domain.SendChannelMessageRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, RandomID: 91002,
		Message: "channel post", Date: 400,
	})
	if err != nil {
		t.Fatalf("channel SendMessage: %v", err)
	}
	forwarded, err := fixture.router.BotAPIForwardMessage(fixture.ctx, fixture.bot.ID, fixture.owner.ID, -botAPIChannelChatIDBase-fixture.channel.ID, post.Message.ID, true, true, 0)
	if err != nil {
		t.Fatalf("BotAPIForwardMessage: %v", err)
	}
	if forwarded.Body != "channel post" || !forwarded.Silent || !forwarded.NoForwards {
		t.Fatalf("forwarded = %+v", forwarded)
	}
	if forwarded.Forward == nil || forwarded.Forward.From != (domain.Peer{Type: domain.PeerTypeUser, ID: fixture.owner.ID}) {
		t.Fatalf("forward header = %+v", forwarded.Forward)
	}
}

func TestBotAPIForwardRejectsUnknownMessageAndForwardsRestriction(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, true)
	if _, err := fixture.router.BotAPIForwardMessage(fixture.ctx, fixture.bot.ID, fixture.owner.ID, fixture.owner.ID, 424242, false, false, 0); err == nil {
		t.Fatal("forward of unknown message succeeded")
	}
	sent, err := fixture.messages.SendPrivateText(fixture.ctx, fixture.owner.ID, domain.SendPrivateTextRequest{
		SenderUserID: fixture.owner.ID, RecipientUserID: fixture.bot.ID,
		RandomID: 91003, Message: "protected", Date: 300, NoForwards: true,
	})
	if err != nil {
		t.Fatalf("SendPrivateText: %v", err)
	}
	if _, err := fixture.router.BotAPIForwardMessage(fixture.ctx, fixture.bot.ID, fixture.bot.ID, fixture.owner.ID, sent.RecipientMessage.ID, false, false, 0); err == nil {
		t.Fatal("forward of no-forwards message succeeded")
	}
}

func TestBotAPISetMessageReactionPrivateAppliesAndClears(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, true)
	sent, err := fixture.messages.SendPrivateText(fixture.ctx, fixture.owner.ID, domain.SendPrivateTextRequest{
		SenderUserID: fixture.owner.ID, RecipientUserID: fixture.bot.ID,
		RandomID: 91004, Message: "react to me", Date: 300,
	})
	if err != nil {
		t.Fatalf("SendPrivateText: %v", err)
	}
	ok, err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, sent.RecipientMessage.ID, []domain.MessageReaction{
		{Type: domain.MessageReactionEmoji, Emoticon: "👍"},
	})
	if err != nil || !ok {
		t.Fatalf("set reaction = %v, %v", ok, err)
	}
	reactions, err := fixture.messages.GetMessageReactions(fixture.ctx, fixture.bot.ID, domain.PrivateMessageReactionsRequest{
		OwnerUserID: fixture.bot.ID,
		Peer:        domain.Peer{Type: domain.PeerTypeUser, ID: fixture.owner.ID},
		IDs:         []int{sent.RecipientMessage.ID},
	})
	if err != nil || len(reactions.Messages) != 1 || reactions.Messages[0].Reactions == nil || len(reactions.Messages[0].Reactions.Results) != 1 {
		t.Fatalf("reactions = %+v err=%v", reactions, err)
	}
	if ok, err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, sent.RecipientMessage.ID, nil); err != nil || !ok {
		t.Fatalf("clear reaction = %v, %v", ok, err)
	}
	reactions, err = fixture.messages.GetMessageReactions(fixture.ctx, fixture.bot.ID, domain.PrivateMessageReactionsRequest{
		OwnerUserID: fixture.bot.ID,
		Peer:        domain.Peer{Type: domain.PeerTypeUser, ID: fixture.owner.ID},
		IDs:         []int{sent.RecipientMessage.ID},
	})
	if err != nil {
		t.Fatalf("GetMessageReactions after clear: %v", err)
	}
	if len(reactions.Messages) == 1 && reactions.Messages[0].Reactions != nil && len(reactions.Messages[0].Reactions.Results) != 0 {
		t.Fatalf("reaction not cleared: %+v", reactions.Messages[0].Reactions)
	}
}

func TestBotAPISendChatActionPrivateAndChannel(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, true)
	if err := fixture.router.BotAPISendChatAction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, "typing"); err != nil {
		t.Fatalf("private chat action: %v", err)
	}
	if err := fixture.router.BotAPISendChatAction(fixture.ctx, fixture.bot.ID, -botAPIChannelChatIDBase-fixture.channel.ID, "upload_photo"); err != nil {
		t.Fatalf("channel chat action: %v", err)
	}
	if err := fixture.router.BotAPISendChatAction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, "dancing"); err == nil {
		t.Fatal("unknown chat action accepted")
	}
}
