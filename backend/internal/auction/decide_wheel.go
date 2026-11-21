package auction

// The auction wheel's commands (M2, m2-design §2.2).

func decideWheelSpin(s *Auction, c WheelSpin, ctx DecideContext) ([]Payload, error) {
	return nil, errorf(CodeInvalid, "not implemented") // M2-01
}

func decideWheelConfirm(s *Auction, c WheelConfirm, ctx DecideContext) ([]Payload, error) {
	return nil, errorf(CodeInvalid, "not implemented") // M2-05
}
