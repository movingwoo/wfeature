package lgt_test

import (
	"context"
	"errors"
	"testing"
)

type blankLadderSession struct {
	lgtLadderSession
	edges          []bool
	lit            byte
	ticks, paintAt int
	fail           error
	flushes        uint64
}

func (s *blankLadderSession) SendKey(down bool, _ uint32) { s.edges = append(s.edges, down) }
func (s *blankLadderSession) Flushes() uint64             { return s.flushes }
func (s *blankLadderSession) Frame() ([]byte, int, int, bool) {
	return []byte{s.lit, 0, 0, 255}, 1, 1, true
}
func (s *blankLadderSession) Tick(context.Context) error {
	s.ticks++
	if s.ticks == s.paintAt {
		s.lit = 1
		s.flushes++
	}
	return s.fail
}
func TestBlankFrameWakeRequiresVisibleContentAndReleasesKey(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flushes uint64
		paintAt int
		fail    error
		edges   int
		lit     bool
	}{
		{"no presentation", 0, 0, nil, 0, false},
		{"stays dark", 1, 0, nil, 2, false},
		{"already lit", 1, -1, nil, 0, true},
		{"first light", 1, 2, nil, 2, true},
		{"tick error", 1, 0, errors.New("tick"), 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &blankLadderSession{flushes: tc.flushes, paintAt: tc.paintAt, fail: tc.fail}
			if tc.paintAt < 0 {
				s.lit = 1
			}
			_, err := wakeBlankFrame(t, s)
			if !errors.Is(err, tc.fail) || len(s.edges) != tc.edges || len(s.edges) > 0 && (!s.edges[0] || s.edges[1]) || framePainted(s) != tc.lit || s.ticks > localLadderHoldTicks {
				t.Fatalf("edges=%v ticks=%d lit=%d error=%v", s.edges, s.ticks, s.lit, err)
			}
		})
	}
}
