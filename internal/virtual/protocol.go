// Package virtual contains the wire types shared by the controller and
// the two isolated synthetic LiveKit endpoints.
package virtual

import (
	"time"

	"lk-network-lab/internal/result"
)

const (
	Duration = 10 * time.Minute
	Lease    = 6 * time.Second
)

// Heartbeat is sent by a client identified by its own TLS certificate.
// An idle poll marks a restarted client until it acknowledges a new grant.
type Heartbeat struct {
	Call       string `json:"call"`
	SID        string `json:"sid,omitempty"`
	Joined     bool   `json:"joined"`
	Sent       uint64 `json:"sent"`
	Received   uint64 `json:"received"`
	Gap        int64  `json:"gapMs"`
	Longest    int64  `json:"longestMs"`
	Reconnects uint64 `json:"reconnects"`
	Missed     uint64 `json:"missedPolls"`
}

// Grant is returned only over the dedicated mutually authenticated socket.
type Grant struct {
	Call  string `json:"call,omitempty"`
	Token string `json:"token,omitempty"`
}

type Endpoint struct {
	Heartbeat
	ID     string `json:"id"`
	Online bool   `json:"online"`
	Fresh  bool   `json:"fresh"`
	Seen   int64  `json:"seen"`
}

type Status struct {
	Call     string      `json:"call,omitempty"`
	Until    int64       `json:"until,omitempty"`
	Starting bool        `json:"starting"`
	Peers    [2]Endpoint `json:"peers"`
	Rows     int         `json:"sfuRows"`
}

// SFU is a private process handle. It must never be part of an API response.
type SFU struct {
	Origin string
	Tokens [2]string
	Done   <-chan struct{}
	Rows   func() int
	Read   func(int) []result.Row
	Stop   func()
}

type Launch func(host string, udp int, call string) (*SFU, error)
