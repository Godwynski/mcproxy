package main

import "testing"

func TestParseTargetReadsMultiLineConsoleReply(t *testing.T) {
	log := []byte("> querytarget \"Player1\"\n[2026-12-06 18:35:02:430 INFO] Target data: [\n   {\n      \"dimension\" : 0,\n      \"position\" : {\n         \"x\" : 16.36796569824219,\n         \"y\" : 131.1200103759766,\n         \"z\" : 0.50\n      },\n      \"yRot\" : -90.0\n   }\n]\n> tp \"Player1\" 0.5 200 0.5\n")
	pos, ok := parseTarget(log)
	if !ok || pos[0] < 16.36 || pos[0] > 16.37 || pos[1] < 131.11 || pos[1] > 131.13 || pos[2] != 0.5 {
		t.Fatalf("parseTarget = %v, %v", pos, ok)
	}
}

func TestParseTargetRejectsMissingOrBrokenReplies(t *testing.T) {
	for _, in := range []string{"", "Teleported Player1 to 0.50, 200.00, 0.50\n", "Target data: [\n   {not json}\n]\n", "Target data: [\n]\n"} {
		if _, ok := parseTarget([]byte(in)); ok {
			t.Fatalf("parseTarget(%q) reported a position", in)
		}
	}
}

func TestRescueRunsParsesOrder(t *testing.T) {
	got := rescueRuns("control, rockets,rockets,bogus")
	want := []bool{false, true, true, false}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestTimerRatesKeepsOnlySaneRates(t *testing.T) {
	got := timerRates("1, 2,0,11,x,3")
	want := []int{1, 2, 3}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
