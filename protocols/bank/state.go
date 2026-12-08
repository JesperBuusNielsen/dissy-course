package bank

import "github.com/JesperBuusNielsen/dissy-course/payment"

// State is the same deterministic account engine used by the dummy wallet edge.
// Bank supplies authenticated ordered records; payment.Ledger supplies its local
// order. Both use identical settlement, balances, and historical activity rules.
type State = payment.State
