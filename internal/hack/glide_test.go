package hack

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

type flightRecord struct {
	in       map[uint64]flyInput
	at       []uint64 // ticks the server reported
	pos, vel map[uint64]mgl32.Vec3
	burn     []flightRocket
	opened   uint64
}

// readFlight reads a flight recorded on a real Bedrock server.
func readFlight(t *testing.T, file string) flightRecord {
	t.Helper()
	f, err := os.Open("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := flightRecord{in: map[uint64]flyInput{}, pos: map[uint64]mgl32.Vec3{}, vel: map[uint64]mgl32.Vec3{}}
	var fired, added uint64
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var tick uint64
		var in flyInput
		var p, v mgl32.Vec3
		var what string
		line := sc.Text()
		switch line[0] {
		case 'I':
			if _, err := fmt.Sscanf(line, "I %d %f %f %t %t", &tick, &in.pitch, &in.yaw, &in.open, &in.rocket); err != nil {
				t.Fatal(line, err)
			}
			r.in[tick] = in
			if in.open {
				r.opened = tick
			}
			if in.rocket {
				fired = tick
			}
		case 'C':
			if _, err := fmt.Sscanf(line, "C %d %f %f %f %f %f %f", &tick, &p[0], &p[1], &p[2], &v[0], &v[1], &v[2]); err != nil {
				t.Fatal(line, err)
			}
			r.at = append(r.at, tick)
			r.pos[tick], r.vel[tick] = p, v
		case 'A':
			if _, err := fmt.Sscanf(line, "A %d %s", &tick, &what); err != nil {
				t.Fatal(line, err)
			}
			if what == "add" {
				added = tick
			} else {
				r.burn = append(r.burn, flightRocket{from: fired, until: fired + tick - added})
			}
		}
	}
	if len(r.at) < 10 || r.opened == 0 {
		t.Fatalf("%s: %d reports, opened at %d", file, len(r.at), r.opened)
	}
	return r
}

// replay flies the recorded inputs from the first report after the opening. It returns the largest error
// in speed over the whole flight, and in position from one report to the next: the recording's bot claimed
// to be 5 blocks off to make the server report, and the server gives in to such a claim by up to 0.3.
func (r flightRecord) replay(slow bool) (speed, position float32, reports int) {
	var b puppetBody
	var last uint64
	for _, at := range r.at {
		if at < r.opened {
			continue
		}
		if last == 0 {
			b, last = puppetBody{feet: r.pos[at], vel: r.vel[at]}, at
			continue
		}
		for ; last < at; last++ {
			in := r.in[last+1]
			c := glideCmd{on: true, pitch: in.pitch, yaw: in.yaw, slowFall: slow}
			for _, k := range r.burn {
				if last+1 >= k.from && last+1 < k.until {
					c.rockets++
				}
			}
			b.vel = glideStep(b.vel, c)
			b.feet = b.feet.Add(b.vel)
		}
		speed = max(speed, b.vel.Sub(r.vel[at]).Len())
		position = max(position, b.feet.Sub(r.pos[at]).Len())
		b.feet = r.pos[at]
		reports++
	}
	return speed, position, reports
}

func TestGlideMatchesTheRealServer(t *testing.T) {
	r := readFlight(t, "elytra_flight.txt")
	if len(r.burn) != 2 {
		t.Fatalf("recording has %d rockets, want 2", len(r.burn))
	}
	speed, position, n := r.replay(false)
	if n < 40 || speed > 0.0005 || position > 0.3 {
		t.Fatalf("over %d reports of dives, climbs, turns and rockets: speed off by %.5f, position by %.3f", n, speed, position)
	}
}

func TestGlideWithSlowFallingMatchesTheRealServer(t *testing.T) {
	r := readFlight(t, "elytra_slow_falling.txt")
	if speed, position, n := r.replay(true); n < 20 || speed > 0.0005 || position > 0.3 {
		t.Fatalf("speed off by %.5f, position by %.3f over %d reports", speed, position, n)
	}
	if speed, _, _ := r.replay(false); speed < 0.05 {
		t.Fatal("the recording does not show the effect")
	}
}

func TestGlideGainsHeightWithoutRockets(t *testing.T) {
	// The trick free flight rests on: over a dive and a pull-up the height comes back with interest.
	v, y := mgl32.Vec3{0.9, 0, 0}, float32(0)
	look, rising, crest, since := float32(37), false, float32(0), 0
	for range 20 * 60 {
		want := float32(37)
		if !rising && v[0] >= 2.15 {
			rising, since = true, 0
		}
		if rising {
			since++
			want = 0.8*float32(since) - 64
			if v[1] <= 0.1 && since > 8 {
				rising, crest = false, y
			}
		}
		look = turnToward(look, want, pilotTurn)
		v = glideStep(v, glideCmd{pitch: look, yaw: -90})
		y += v[1]
	}
	if crest < 40 {
		t.Fatalf("one minute of waves ends at a crest of %.0f, want a gain of 40 or more", crest)
	}
	if !strings.HasPrefix(fmt.Sprintf("%.0f", v[2]), "0") && !strings.HasPrefix(fmt.Sprintf("%.0f", v[2]), "-0") {
		t.Fatalf("drifted sideways: %v", v)
	}
}
