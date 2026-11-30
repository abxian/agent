package model

// Task numbers are part of the dashboard protocol.
const (
	TaskTypeKeepalive    = 7
	TaskTypeTerminalGRPC = 8
)

type TerminalTask struct {
	StreamID string
}
