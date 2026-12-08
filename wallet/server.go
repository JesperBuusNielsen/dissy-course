// Package wallet serves the teaching wallet and a small HTTP boundary around
// its payment backend. The browser owns keys; this server sees signed payments.
package wallet

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"

	"github.com/JesperBuusNielsen/dissy-course/payment"
)

//go:embed static
var assets embed.FS

// Handler serves both the local wallet and its edge API. The public wallet may
// instead use Export to run on a stable HTTPS origin with a separate edgeURL.
func Handler(backend Backend, edgeURL string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/network", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, backend.Network())
	})
	mux.HandleFunc("GET /api/head", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("nid") != backend.Network().NID {
			writeError(w, http.StatusBadRequest, "Unsupported network.")
			return
		}
		// This identifies an observation, not a wallet or an account.
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			writeError(w, http.StatusInternalServerError, "Could not identify the request.")
			return
		}
		head, err := backend.Head(r.Context(), backend.Network().NID, hex.EncodeToString(nonce[:]))
		if err != nil {
			writeReadError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, head)
	})
	for _, operation := range []string{"balance", "transactions"} {
		mux.HandleFunc("POST /api/"+operation, func(w http.ResponseWriter, r *http.Request) {
			var signed payment.SignedRead
			if !decodeRequest(w, r, &signed) {
				return
			}
			network := backend.Network()
			claim, err := payment.VerifyReadForNetwork(network.NID, network.ReaderID, signed)
			if err != nil || claim.Operation != operation {
				writeError(w, http.StatusForbidden, "This signature does not authorize this account read.")
				return
			}
			if operation == "balance" {
				result, err := backend.Balance(r.Context(), signed)
				if err != nil {
					writeReadError(w, err)
					return
				}
				writeJSON(w, http.StatusOK, result)
			} else {
				result, err := backend.Transactions(r.Context(), signed)
				if err != nil {
					writeReadError(w, err)
					return
				}
				writeJSON(w, http.StatusOK, result)
			}
		})
	}
	mux.HandleFunc("POST /api/payments", func(w http.ResponseWriter, r *http.Request) {
		var signed payment.SignedPayment
		if !decodeRequest(w, r, &signed) {
			return
		}
		if _, err := payment.VerifyForNetwork(backend.Network().NID, signed); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		receipt, err := backend.Submit(r.Context(), signed)
		if err != nil {
			writeReadError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, receipt)
	})
	mux.HandleFunc("GET /config.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"edgeURL": edgeURL, "nid": backend.Network().NID})
	})
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	files := http.FileServer(http.FS(static))
	mux.Handle("GET /", files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Signatures authorize payments and exact account reads. No cookies are
		// used, so the same wallet can deliberately select another HTTPS edge.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// This bounds malformed HTTP input, not DISSY protocol messages. The signed
// request formats are small; complete transaction-history replies are not capped.
func decodeRequest(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid signed request JSON.")
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "Expected exactly one signed request.")
		return false
	}
	return true
}

// writeReadError reports a future-height conflict separately from an
// unavailable read backend.
func writeReadError(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable
	if errors.Is(err, payment.ErrFutureHeight) {
		status = http.StatusConflict
	}
	writeError(w, status, err.Error())
}

// writeJSON returns a typed wallet response with the supplied HTTP status.
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// writeError returns the error object the wallet displays for a failed request.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
