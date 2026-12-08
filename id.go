package dissy

import (
	"fmt"
	"strings"
)

// ID is a flat name such as party4, ready, or session5.
// Valid IDs contain only ASCII letters and digits.
type ID string

// String returns the local name used in messages and diagnostics.
func (id ID) String() string { return string(id) }

// Valid reports whether this name is a nonempty ASCII alphanumeric identifier.
func (id ID) Valid() bool {
	if id == "" {
		return false
	}
	for _, c := range []byte(id) {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// NewID validates and constructs a flat identifier.
func NewID(value string) (ID, error) {
	id := ID(value)
	if !id.Valid() {
		return "", fmt.Errorf("invalid ID %q: IDs must be non-empty and ASCII alphanumeric", value)
	}
	return id, nil
}

// MustID constructs a flat identifier and panics if it is invalid.
func MustID(value string) ID {
	id, err := NewID(value)
	if err != nil {
		panic(err)
	}
	return id
}

// SID is an absolute slash-separated session identifier such as /base/session5.
type SID string

// String returns the slash-separated session path used in histories and diagrams.
func (sid SID) String() string { return string(sid) }

// Valid checks that the absolute session path consists of one or more valid
// identifiers.
func (sid SID) Valid() bool {
	value := string(sid)
	if !strings.HasPrefix(value, "/") || value == "/" || strings.HasSuffix(value, "/") {
		return false
	}
	for _, part := range strings.Split(value[1:], "/") {
		if !ID(part).Valid() {
			return false
		}
	}
	return true
}

// NewSID validates and constructs an absolute session identifier.
func NewSID(value string) (SID, error) {
	sid := SID(value)
	if !sid.Valid() {
		return "", fmt.Errorf("invalid SID %q: expected /ID[/ID...]", value)
	}
	return sid, nil
}

// MustSID constructs an absolute session identifier and panics if it is invalid.
func MustSID(value string) SID {
	sid, err := NewSID(value)
	if err != nil {
		panic(err)
	}
	return sid
}

// BaseSID is the session of each Party's application entry point.
const BaseSID SID = "/base"

// Child appends one local child name to this actor's session path.
func (sid SID) Child(child ID) SID {
	mustValidSID(sid)
	mustValidID("child", child)
	return SID(string(sid) + "/" + string(child))
}

// Parent removes the final child name. The root session has no parent.
func (sid SID) Parent() (SID, bool) {
	mustValidSID(sid)
	lastSlash := strings.LastIndex(string(sid), "/")
	if lastSlash == 0 {
		return "", false
	}
	return SID(string(sid)[:lastSlash]), true
}

// LocalID returns the final component of a SID.
func (sid SID) LocalID() ID {
	mustValidSID(sid)
	lastSlash := strings.LastIndex(string(sid), "/")
	return ID(string(sid)[lastSlash+1:])
}

// Endpoint identifies one Actor by its SID and Party.
type Endpoint struct {
	SID   SID `json:"sid"`
	Party ID  `json:"party"`
}

// String identifies an actor by both its session path and its party.
func (e Endpoint) String() string {
	return fmt.Sprintf("(%s,%s)", e.SID, e.Party)
}

// Child returns the same party's endpoint in a direct child session.
func (e Endpoint) Child(child ID) Endpoint {
	if !e.valid() {
		panic(fmt.Sprintf("invalid endpoint %s", e))
	}
	return Endpoint{SID: e.SID.Child(child), Party: e.Party}
}

// Parent returns the same party's endpoint in the parent session.
func (e Endpoint) Parent() (Endpoint, bool) {
	if !e.valid() {
		panic(fmt.Sprintf("invalid endpoint %s", e))
	}
	parentSID, exists := e.SID.Parent()
	if !exists {
		return Endpoint{}, false
	}
	return Endpoint{SID: parentSID, Party: e.Party}, true
}

// valid checks both coordinates before this endpoint is used in a framework event.
func (e Endpoint) valid() bool { return e.SID.Valid() && e.Party.Valid() }

// mustValidID reports an invalid name as a programming violation at the protocol
// boundary.
func mustValidID(label string, id ID) {
	if !id.Valid() {
		panic(fmt.Sprintf("invalid %s ID %q", label, id))
	}
}

// mustValidSID checks a protocol-supplied path before looking up its session.
func mustValidSID(sid SID) {
	if !sid.Valid() {
		panic(fmt.Sprintf("invalid SID %q", sid))
	}
}
