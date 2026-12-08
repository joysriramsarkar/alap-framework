package a11y

import (
	"strings"
	"sync"
)

// LivePoliteness controls how urgently an announcement should be delivered.
type LivePoliteness string

const (
	// LiveOff marks a node as not being a live region.
	LiveOff LivePoliteness = "off"
	// LivePolite waits for a natural pause before announcing.
	LivePolite LivePoliteness = "polite"
	// LiveAssertive interrupts the current speech immediately.
	LiveAssertive LivePoliteness = "assertive"
)

// DefaultAnnouncerCapacity is used when NewAnnouncer is given a non-positive
// capacity.
const DefaultAnnouncerCapacity = 64

// Announcement is one queued live-region update.
type Announcement struct {
	// Seq is a monotonically increasing enqueue sequence number. It is assigned
	// by Announcer and is unique per Announcer instance.
	Seq uint64
	// NodeID identifies the live region that produced the announcement.
	NodeID string
	// Text is the announced text.
	Text string
	// Politeness is LivePolite or LiveAssertive for queued announcements.
	Politeness LivePoliteness
}

// Announcer is a bounded, concurrency-safe queue of live-region announcements.
//
// Assertive announcements always drain before polite announcements. Within each
// priority, order is FIFO by enqueue sequence.
//
// When the queue is full:
//
//   - A polite announcement evicts the oldest polite announcement. If the queue
//     contains only assertive announcements, the incoming polite announcement
//     is dropped.
//   - An assertive announcement evicts the oldest polite announcement; if there
//     is none, it evicts the oldest assertive announcement.
//
// This preserves urgent information at the cost of older queued text. Dropped
// counts every announcement discarded, whether incoming or evicted.
//
// Announcer is safe for concurrent use.
type Announcer struct {
	mu        sync.Mutex
	capacity  int
	seq       uint64
	polite    []Announcement
	assertive []Announcement
	dropped   int
}

// NewAnnouncer creates an announcer with a bounded combined queue. A capacity
// less than or equal to zero selects DefaultAnnouncerCapacity.
func NewAnnouncer(capacity int) *Announcer {
	if capacity <= 0 {
		capacity = DefaultAnnouncerCapacity
	}
	return &Announcer{capacity: capacity}
}

// Capacity returns the maximum combined number of queued announcements.
func (a *Announcer) Capacity() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.capacity
}

// Len returns the number of queued announcements.
func (a *Announcer) Len() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.polite) + len(a.assertive)
}

// Dropped returns the total number of announcements discarded due to capacity.
func (a *Announcer) Dropped() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dropped
}

// Announce queues a polite announcement. Empty or whitespace-only text is
// ignored.
func (a *Announcer) Announce(text string) bool {
	return a.AnnounceWith(Announcement{Text: text, Politeness: LivePolite})
}

// Polite is an alias for Announce.
func (a *Announcer) Polite(text string) bool {
	return a.Announce(text)
}

// Assertive queues an assertive announcement. Empty or whitespace-only text is
// ignored.
func (a *Announcer) Assertive(text string) bool {
	return a.AnnounceWith(Announcement{Text: text, Politeness: LiveAssertive})
}

// AnnounceWith queues an announcement with an explicit node ID and politeness.
// Empty text is ignored. An empty politeness defaults to polite; LiveOff is
// ignored because an off live region must not announce.
func (a *Announcer) AnnounceWith(announcement Announcement) bool {
	if a == nil || strings.TrimSpace(announcement.Text) == "" {
		return false
	}
	politeness := announcement.Politeness
	switch politeness {
	case "":
		politeness = LivePolite
	case LiveOff:
		return false
	case LivePolite, LiveAssertive:
	default:
		politeness = LivePolite
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.makeRoomLocked(politeness) {
		return false
	}
	a.seq++
	announcement.Seq = a.seq
	announcement.Politeness = politeness
	if politeness == LiveAssertive {
		a.assertive = append(a.assertive, announcement)
	} else {
		a.polite = append(a.polite, announcement)
	}
	return true
}

// makeRoomLocked evicts entries until the queue has room for one more
// announcement. It reports whether the incoming announcement should be kept.
func (a *Announcer) makeRoomLocked(incoming LivePoliteness) bool {
	if len(a.polite)+len(a.assertive) < a.capacity {
		return true
	}
	if len(a.polite) > 0 {
		a.polite = a.polite[1:]
		a.dropped++
		return true
	}
	if incoming == LiveAssertive && len(a.assertive) > 0 {
		a.assertive = a.assertive[1:]
		a.dropped++
		return true
	}
	// Full of assertive announcements and the incoming one is polite: drop it.
	a.dropped++
	return false
}

// Drain removes and returns all queued announcements, assertive first, then
// polite. Each priority is FIFO. The returned slice is owned by the caller.
func (a *Announcer) Drain() []Announcement {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	total := len(a.assertive) + len(a.polite)
	if total == 0 {
		return nil
	}
	drained := make([]Announcement, 0, total)
	drained = append(drained, a.assertive...)
	drained = append(drained, a.polite...)
	a.assertive = nil
	a.polite = nil
	return drained
}

// Clear removes all queued announcements without resetting counters.
func (a *Announcer) Clear() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.assertive = nil
	a.polite = nil
}
