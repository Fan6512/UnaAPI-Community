package referral

// RebateAmountFromBasis 是返利算术的唯一 owner；仓储只读取快照并复用该计算。
func RebateAmountFromBasis(basis Amount, rateBPS int) Amount {
	if basis <= 0 || rateBPS <= 0 {
		return 0
	}
	return Amount(int64(basis) * int64(rateBPS) / 10000)
}
