// Command client sends a structured withdrawal request and reads its reply
// over a loopback TCP connection.
// WithdrawalRequest names the account, amount and request ID. WithdrawalReply
// echoes the ID and reports the decision and balance.
// DISSYF SNIPPET TCPJSONClient BEGIN
package main

import (
	"encoding/json"
	"fmt"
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
	conn, err := net.Dial("tcp", "127.0.0.1:18081")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	request := WithdrawalRequest{
		RequestID: "withdrawal-001",
		Account:   "alice",
		Amount:    70,
	}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		log.Fatal(err)
	}

	var reply WithdrawalReply
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		log.Fatal(err)
	}

	fmt.Printf("request %s: accepted=%t, balance=%d, reason=%q\n",
		reply.RequestID, reply.Accepted, reply.Balance, reply.Reason)
}

// DISSYF SNIPPET TCPJSONClient END
