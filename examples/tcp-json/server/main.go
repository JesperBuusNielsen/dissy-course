// Command server receives withdrawal requests and returns the account balance
// over loopback TCP.
// WithdrawalRequest is the single client instruction this process reads.
// WithdrawalReply echoes its ID and carries the resulting balance or a reason
// for declining.
// DISSYF SNIPPET TCPJSONServer BEGIN
package main

import (
	"encoding/json"
	"log"
	"net"
)

type WithdrawalRequest struct {
	RequestID string `json:"request_id"`
	Account   string `json:"account"`
	Amount    int64  `json:"amount"`
}

type WithdrawalReply struct {
	RequestID string `json:"request_id"`
	Accepted  bool   `json:"accepted"`
	Balance   int64  `json:"balance"`
	Reason    string `json:"reason,omitempty"`
}

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:18081")
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	log.Printf("ATM server listening on %s", listener.Addr())

	conn, err := listener.Accept()
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	var request WithdrawalRequest
	if err := json.NewDecoder(conn).Decode(&request); err != nil {
		log.Fatal(err)
	}

	balance := int64(100)
	reply := WithdrawalReply{
		RequestID: request.RequestID,
		Balance:   balance,
	}

	switch {
	case request.Account != "alice":
		reply.Reason = "unknown account"
	case request.Amount <= 0:
		reply.Reason = "amount must be positive"
	case request.Amount > balance:
		reply.Reason = "insufficient funds"
	default:
		reply.Accepted = true
		reply.Balance = balance - request.Amount
	}

	if err := json.NewEncoder(conn).Encode(reply); err != nil {
		log.Fatal(err)
	}
}

// DISSYF SNIPPET TCPJSONServer END
