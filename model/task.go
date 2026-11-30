package model

// Task numbers are part of the dashboard protocol.
const (
	TaskTypeKeepalive    = 7
	TaskTypeTerminalGRPC = 8
	TaskTypeNAT          = 9
)

type TerminalTask struct {
	StreamID string
}

type TaskNAT struct {
	StreamID string
	Host     string
}
