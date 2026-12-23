package proxy

import (
	"fmt"
	"testing"
)

func TestFeedStripsColoursAndKeepsNewest(t *testing.T) {
	var f feed
	f.add("§b[hacks]§r Diamond Miner §aon")
	got := f.since(0)
	if len(got) != 1 || got[0].Text != "[hacks] Diamond Miner on" || got[0].Seq != 1 {
		t.Fatalf("got %+v", got)
	}
	for i := 0; i < feedCap+10; i++ {
		f.add(fmt.Sprint(i))
	}
	all := f.since(0)
	if len(all) != feedCap {
		t.Fatalf("kept %d lines, want %d", len(all), feedCap)
	}
	if last := all[len(all)-1]; last.Text != fmt.Sprint(feedCap+9) {
		t.Fatalf("last = %q", last.Text)
	}
	if n := len(f.since(all[len(all)-2].Seq)); n != 1 {
		t.Fatalf("since second-last returned %d, want 1", n)
	}
	if f.latest() != uint64(feedCap+11) {
		t.Fatalf("latest = %d, want %d", f.latest(), feedCap+11)
	}
	var nilFeed *feed
	nilFeed.add("ignored") // sessions built in tests have no feed
	if got := nilFeed.latest(); got != 0 {
		t.Fatalf("nilFeed.latest() = %d, want 0", got)
	}
	if got := nilFeed.since(0); len(got) != 0 {
		t.Fatalf("nilFeed.since(0) = %+v, want empty", got)
	}
}
