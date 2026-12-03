package domain

// BotAPIMediaGroupItem is one validated InputMedia item of a Bot API
// sendMediaGroup request. The HTTP boundary resolves file ids, remote URLs and
// captions; the RPC boundary turns every item into one durable message and
// binds the batch together with a shared GroupedID.
type BotAPIMediaGroupItem struct {
	// Kind is one of "photo", "video" or "document".
	Kind     string
	File     BotAPIFileInput
	Caption  string
	Entities []MessageEntity
}
