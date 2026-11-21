package auction

// Stubs for M1 commands whose rules land story by story (m1-design §9.3). Each returns
// CodeInvalid "not implemented" until its story's commit replaces it.

func notImplemented(what string) ([]Payload, error) {
	return nil, errorf(CodeInvalid, "%s: not implemented", what)
}

func decideTimer(*Auction, Command, DecideContext) ([]Payload, error) {
	return notImplemented("timer")
}
func decideSplitBid(*Auction, SplitBid, DecideContext) ([]Payload, error) {
	return notImplemented(CmdQueueSplit)
}
func decideMergeLots(*Auction, MergeLots, DecideContext) ([]Payload, error) {
	return notImplemented(CmdLotMerge)
}
func decideLockLot(*Auction, LockLot) ([]Payload, error) { return notImplemented(CmdLotLock) }
func decideEndAuction(*Auction, EndAuction, DecideContext) ([]Payload, error) {
	return notImplemented(CmdAuctionEnd)
}
func decideRenameAuction(*Auction, RenameAuction) ([]Payload, error) {
	return notImplemented(CmdAuctionRename)
}
func decideSetAuctionType(*Auction, SetAuctionType) ([]Payload, error) {
	return notImplemented(CmdAuctionSetType)
}
func decideClearLots(*Auction) ([]Payload, error) { return notImplemented(CmdLotsClear) }
func decideReplaceLots(*Auction, ReplaceLots, DecideContext) ([]Payload, error) {
	return notImplemented(CmdLotsReplace)
}
func decideUnsplit(*Auction, unsplit) ([]Payload, error) { return notImplemented("unsplit") }
func decideUnmerge(*Auction, unmerge, DecideContext) ([]Payload, error) {
	return notImplemented("unmerge")
}
func decideReplaceLotsInverse(*Auction, replaceLots, DecideContext) ([]Payload, error) {
	return notImplemented("replaceLots")
}

func autosaveOf(Auction, Command) []SavedLot                            { return nil }
func autoExtend(Auction, Command, []Event, DecideContext) (Event, bool) { return Event{}, false }
