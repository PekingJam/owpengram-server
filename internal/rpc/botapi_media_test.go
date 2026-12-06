package rpc

import (
	"testing"

	"telesrv/internal/domain"
)

// Regression: Bot API sendVoice/sendAudio to ordinary chats used to answer
// MEDIA_INVALID because the non-ephemeral send path only knew how to build
// photo/document media. Document-backed kinds must land as documents carrying
// kind-specific audio attributes (Voice flag, duration, title/performer).
func TestBotAPISendMediaVoiceAndAudioCarryAudioAttributes(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, true)
	fixture.router.deps.Files = &fakeFiles{}
	payload := []byte("OggS-fake-payload")

	sent, err := fixture.router.BotAPISendMedia(fixture.ctx, fixture.bot.ID, fixture.owner.ID, "voice",
		domain.BotAPIFileInput{Bytes: payload, FileName: "voice.ogg", MimeType: "audio/ogg", Duration: 7},
		domain.BotAPIFileInput{}, "", nil, nil, false, 0)
	if err != nil {
		t.Fatalf("BotAPISendMedia voice: %v", err)
	}
	assertAudioAttr(t, sent, true, 7, "", "")

	audio, err := fixture.router.BotAPISendMedia(fixture.ctx, fixture.bot.ID, fixture.owner.ID, "audio",
		domain.BotAPIFileInput{Bytes: payload, FileName: "song.mp3", MimeType: "audio/mpeg", Duration: 9,
			Title: "Song", Performer: "Singer"},
		domain.BotAPIFileInput{}, "caption", nil, nil, false, 0)
	if err != nil {
		t.Fatalf("BotAPISendMedia audio: %v", err)
	}
	assertAudioAttr(t, audio, false, 9, "Song", "Singer")
}

func assertAudioAttr(t *testing.T, msg domain.Message, voice bool, duration int, title, performer string) {
	t.Helper()
	if msg.Media == nil || msg.Media.Document == nil {
		t.Fatalf("message media = %+v, want document", msg.Media)
	}
	for _, attr := range msg.Media.Document.Attributes {
		if attr.Kind != domain.DocAttrAudio {
			continue
		}
		if attr.Voice != voice || attr.AudioDuration != duration || attr.Title != title || attr.Performer != performer {
			t.Fatalf("audio attr = %+v, want voice=%v duration=%d title=%q performer=%q",
				attr, voice, duration, title, performer)
		}
		return
	}
	t.Fatalf("no DocAttrAudio attribute in %+v", msg.Media.Document.Attributes)
}
