// Package transcript holds the harness-neutral model of a session: what a
// harness reader produces and what the archive writer renders.
package transcript

import "time"

// Transcript is one session, reduced to the turns worth keeping.
type Transcript struct {
	Harness      string
	ID           string
	Title        string
	Cwd          string
	Source       string
	SourceSHA256 string
	Started      time.Time
	Ended        time.Time
	Models       []string
	Turns        []Turn
	Abandoned    []Branch
}

// Turn is one kept message. Who is "You" or "Agent".
type Turn struct {
	Who  string
	At   time.Time
	Text string
}

// Branch is a rewound-past branch, split off after the turn at After.
type Branch struct {
	After time.Time
	Turns []Turn
}
