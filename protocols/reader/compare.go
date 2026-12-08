package reader

import (
	"encoding/json"
	"math/big"

	"github.com/JesperBuusNielsen/dissy-course/payment"
)

// Compare decoded values, not JSON whitespace, object-key order, or UTC spelling.
// A matching set of f+1 distinct replicas includes at least one honest replica
// answering at the requested immutable height.
func (pending *pendingRequest) normalizeReply(config Config, reply ServerReply) (Result, string, bool) {
	result := Result{ID: pending.request.ID}
	validHead := func(head *payment.Head) bool {
		if head.NID != config.NID || head.Height != pending.height {
			return false
		}
		head.TimeUTC = head.TimeUTC.Round(0).UTC()
		return true
	}
	switch pending.stage {
	case "time":
		if reply.Head == nil || !validHead(reply.Head) {
			return result, "", false
		}
		result.Head = reply.Head
	case payment.ReadBalance:
		value := reply.Balance
		if value == nil || value.Address != pending.claim.Account || !validHead(&value.Head) {
			return result, "", false
		}
		amount, ok := new(big.Int).SetString(value.Balance, 10)
		if !ok || amount.Sign() < 0 {
			return result, "", false
		}
		value.Balance = amount.String()
		result.Balance = value
	case payment.ReadTransactions:
		value := reply.Transactions
		if value == nil || value.Address != pending.claim.Account || !validHead(&value.Head) {
			return result, "", false
		}
		for _, records := range []*[]payment.TransactionRecord{&value.Executed, &value.Outstanding, &value.TimedOut} {
			if *records == nil {
				*records = []payment.TransactionRecord{}
			}
			for i := range *records {
				record := &(*records)[i]
				record.TimeUTC = record.TimeUTC.Round(0).UTC()
				record.TimedOutTimeUTC = record.TimedOutTimeUTC.Round(0).UTC()
				record.Transaction.ValidUntil = record.Transaction.ValidUntil.Round(0).UTC()
			}
		}
		result.Transactions = value
	default:
		return result, "", false
	}
	encoded, err := json.Marshal(result)
	return result, string(encoded), err == nil
}
