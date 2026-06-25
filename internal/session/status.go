// Package session owns the ccs domain types: the typed Status, the Session model,
// the hook Payload, and the Build assembly logic. It imports only tmux (for Loc).
package session

// Status is a ccs session lifecycle status. It is a named string so it stays
// byte-identical to the DuckDB VARCHAR and the `list --format json` contract.
type Status string

const (
	Working Status = "working"
	Idle    Status = "idle"
	Waiting Status = "waiting"
)

// ParseStatus validates a thrown status string. Unknown -> ("", false) -> caller no-ops.
func ParseStatus(s string) (Status, bool) {
	switch Status(s) {
	case Working, Idle, Waiting:
		return Status(s), true
	}
	return "", false
}
