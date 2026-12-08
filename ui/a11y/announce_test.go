package a11y

import (
	"fmt"
	"sync"
	"testing"
)

func announcementTexts(announcements []Announcement) []string {
	texts := make([]string, len(announcements))
	for index, announcement := range announcements {
		texts[index] = announcement.Text
	}
	return texts
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

func TestAnnouncerPriorityOrdering(t *testing.T) {
	announcer := NewAnnouncer(10)
	announcer.Announce("p1")
	announcer.Announce("p2")
	announcer.Assertive("a1")
	announcer.Assertive("a2")

	drained := announcer.Drain()
	want := []string{"a1", "a2", "p1", "p2"}
	if got := announcementTexts(drained); !equalStrings(got, want) {
		t.Fatalf("drained = %v, want %v", got, want)
	}
	if drained[0].Politeness != LiveAssertive || drained[2].Politeness != LivePolite {
		t.Fatalf("politeness = %q/%q", drained[0].Politeness, drained[2].Politeness)
	}
	if announcer.Len() != 0 {
		t.Fatalf("Len after Drain = %d, want 0", announcer.Len())
	}
	if again := announcer.Drain(); again != nil {
		t.Fatalf("second Drain = %v, want nil", again)
	}
}

func TestAnnouncerSeqIsEnqueueOrder(t *testing.T) {
	announcer := NewAnnouncer(10)
	announcer.Announce("p1")
	announcer.Announce("p2")
	announcer.Assertive("a1")
	drained := announcer.Drain()
	wantSeq := []uint64{3, 1, 2}
	for index, want := range wantSeq {
		if drained[index].Seq != want {
			t.Fatalf("drained[%d].Seq = %d, want %d (text %q)", index, drained[index].Seq, want, drained[index].Text)
		}
	}
}

func TestAnnouncerPoliteOverflowDropsOldest(t *testing.T) {
	announcer := NewAnnouncer(2)
	if !announcer.Announce("p1") || !announcer.Announce("p2") {
		t.Fatal("initial announcements rejected")
	}
	if !announcer.Announce("p3") {
		t.Fatal("newest polite announcement was rejected")
	}
	if announcer.Len() != 2 {
		t.Fatalf("Len = %d, want 2", announcer.Len())
	}
	if announcer.Dropped() != 1 {
		t.Fatalf("Dropped = %d, want 1", announcer.Dropped())
	}
	want := []string{"p2", "p3"}
	if got := announcementTexts(announcer.Drain()); !equalStrings(got, want) {
		t.Fatalf("drained = %v, want %v", got, want)
	}
}

func TestAnnouncerAssertiveEvictsPolite(t *testing.T) {
	announcer := NewAnnouncer(2)
	announcer.Announce("p1")
	announcer.Announce("p2")
	if !announcer.Assertive("a1") {
		t.Fatal("assertive announcement rejected")
	}
	want := []string{"a1", "p2"}
	if got := announcementTexts(announcer.Drain()); !equalStrings(got, want) {
		t.Fatalf("drained = %v, want %v", got, want)
	}
	if announcer.Dropped() != 1 {
		t.Fatalf("Dropped = %d, want 1", announcer.Dropped())
	}
}

func TestAnnouncerPoliteDroppedWhenFullOfAssertive(t *testing.T) {
	announcer := NewAnnouncer(1)
	if !announcer.Assertive("a1") {
		t.Fatal("assertive announcement rejected")
	}
	if announcer.Announce("p1") {
		t.Fatal("polite announcement accepted into a full assertive queue")
	}
	if announcer.Len() != 1 {
		t.Fatalf("Len = %d, want 1", announcer.Len())
	}
	if announcer.Dropped() != 1 {
		t.Fatalf("Dropped = %d, want 1", announcer.Dropped())
	}
	want := []string{"a1"}
	if got := announcementTexts(announcer.Drain()); !equalStrings(got, want) {
		t.Fatalf("drained = %v, want %v", got, want)
	}
}

func TestAnnouncerAssertiveOverflowEvictsOldestAssertive(t *testing.T) {
	announcer := NewAnnouncer(1)
	announcer.Assertive("a1")
	if !announcer.Assertive("a2") {
		t.Fatal("newest assertive announcement rejected")
	}
	want := []string{"a2"}
	if got := announcementTexts(announcer.Drain()); !equalStrings(got, want) {
		t.Fatalf("drained = %v, want %v", got, want)
	}
	if announcer.Dropped() != 1 {
		t.Fatalf("Dropped = %d, want 1", announcer.Dropped())
	}
}

func TestAnnouncerClearAndEmptyInput(t *testing.T) {
	announcer := NewAnnouncer(4)
	if announcer.Announce("") {
		t.Fatal("empty announcement accepted")
	}
	if announcer.Announce("   \t\n") {
		t.Fatal("whitespace announcement accepted")
	}
	if announcer.Assertive("") {
		t.Fatal("empty assertive announcement accepted")
	}
	if announcer.AnnounceWith(Announcement{Text: "off", Politeness: LiveOff}) {
		t.Fatal("LiveOff announcement accepted")
	}
	if announcer.Len() != 0 {
		t.Fatalf("Len = %d, want 0", announcer.Len())
	}

	announcer.Announce("one")
	announcer.Assertive("two")
	announcer.Clear()
	if announcer.Len() != 0 {
		t.Fatalf("Len after Clear = %d, want 0", announcer.Len())
	}
	if drained := announcer.Drain(); drained != nil {
		t.Fatalf("Drain after Clear = %v, want nil", drained)
	}
}

func TestAnnouncerDefaultPolitenessAndMetadata(t *testing.T) {
	announcer := NewAnnouncer(4)
	if !announcer.AnnounceWith(Announcement{NodeID: "live", Text: "saved"}) {
		t.Fatal("announcement with empty politeness rejected")
	}
	if !announcer.AnnounceWith(Announcement{NodeID: "live", Text: "odd", Politeness: LivePoliteness("chorus")}) {
		t.Fatal("unknown politeness rejected")
	}
	drained := announcer.Drain()
	if len(drained) != 2 {
		t.Fatalf("drained = %v", drained)
	}
	if drained[0].NodeID != "live" || drained[0].Politeness != LivePolite {
		t.Fatalf("metadata = %+v", drained[0])
	}
	if drained[1].Politeness != LivePolite {
		t.Fatalf("unknown politeness = %q, want polite", drained[1].Politeness)
	}
}

func TestAnnouncerDefaultCapacity(t *testing.T) {
	if got := NewAnnouncer(0).Capacity(); got != DefaultAnnouncerCapacity {
		t.Fatalf("Capacity = %d, want %d", got, DefaultAnnouncerCapacity)
	}
	if got := NewAnnouncer(-3).Capacity(); got != DefaultAnnouncerCapacity {
		t.Fatalf("Capacity = %d, want %d", got, DefaultAnnouncerCapacity)
	}
	if got := NewAnnouncer(3).Capacity(); got != 3 {
		t.Fatalf("Capacity = %d, want 3", got)
	}
}

func TestAnnouncerNilReceiver(t *testing.T) {
	var announcer *Announcer
	if announcer.Announce("x") {
		t.Fatal("nil announcer accepted an announcement")
	}
	if announcer.Len() != 0 || announcer.Dropped() != 0 || announcer.Capacity() != 0 {
		t.Fatal("nil announcer counters are not zero")
	}
	if announcer.Drain() != nil {
		t.Fatal("nil announcer Drain returned data")
	}
	announcer.Clear()
}

func TestAnnouncerConcurrentAnnounce(t *testing.T) {
	const workers = 32
	const perWorker = 50
	total := workers * perWorker
	announcer := NewAnnouncer(total)

	var waitGroup sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < perWorker; iteration++ {
				text := fmt.Sprintf("w%d-%d", worker, iteration)
				if !announcer.Announce(text) {
					t.Errorf("announcement %q rejected", text)
					return
				}
			}
		}(worker)
	}
	waitGroup.Wait()

	if announcer.Len() != total {
		t.Fatalf("Len = %d, want %d", announcer.Len(), total)
	}
	if announcer.Dropped() != 0 {
		t.Fatalf("Dropped = %d, want 0", announcer.Dropped())
	}
	drained := announcer.Drain()
	if len(drained) != total {
		t.Fatalf("drained %d, want %d", len(drained), total)
	}
	texts := make(map[string]bool, total)
	seqs := make(map[uint64]bool, total)
	for _, announcement := range drained {
		if texts[announcement.Text] {
			t.Fatalf("duplicate announcement text %q", announcement.Text)
		}
		texts[announcement.Text] = true
		if seqs[announcement.Seq] {
			t.Fatalf("duplicate sequence %d", announcement.Seq)
		}
		seqs[announcement.Seq] = true
	}
	for index := 1; index <= total; index++ {
		if !seqs[uint64(index)] {
			t.Fatalf("sequence %d missing from drained announcements", index)
		}
	}
}

func TestAnnouncerConcurrentBounded(t *testing.T) {
	announcer := NewAnnouncer(8)
	var waitGroup sync.WaitGroup
	for worker := 0; worker < 64; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < 8; iteration++ {
				if iteration%2 == 0 {
					announcer.Announce(fmt.Sprintf("p-%d-%d", worker, iteration))
				} else {
					announcer.Assertive(fmt.Sprintf("a-%d-%d", worker, iteration))
				}
			}
		}(worker)
	}
	waitGroup.Wait()

	if announcer.Len() > 8 {
		t.Fatalf("Len = %d exceeds capacity 8", announcer.Len())
	}
	drained := announcer.Drain()
	if len(drained) > 8 {
		t.Fatalf("drained %d exceeds capacity 8", len(drained))
	}
}
