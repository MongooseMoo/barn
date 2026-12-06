package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

type tracebackGroup struct {
	Fingerprint     string `json:"fingerprint"`
	Count           int    `json:"count"`
	First           string `json:"first"`
	Last            string `json:"last"`
	DistinctPlayers int    `json:"distinct_players"`
	Error           string `json:"error"`
	Traceback       string `json:"traceback"`
}

func groupTracebacks(records []record) []tracebackGroup {
	type accumulator struct {
		group       tracebackGroup
		first, last time.Time
		players     map[int64]struct{}
	}
	byFingerprint := make(map[string]*accumulator)
	for _, rec := range records {
		fingerprint, _ := rec.Extra["fingerprint"].(string)
		if fingerprint == "" {
			continue
		}
		entry := byFingerprint[fingerprint]
		if entry == nil {
			entry = &accumulator{
				group:   tracebackGroup{Fingerprint: fingerprint},
				players: make(map[int64]struct{}),
			}
			byFingerprint[fingerprint] = entry
		}
		stamp, _ := time.Parse(time.RFC3339Nano, rec.Time)
		if entry.group.Count == 0 || (!stamp.IsZero() && (entry.first.IsZero() || stamp.Before(entry.first))) {
			entry.first = stamp
			entry.group.First = rec.Time
			entry.group.Error, _ = rec.Extra["error"].(string)
			entry.group.Traceback = rec.Traceback
		}
		if entry.group.Count == 0 || stamp.After(entry.last) {
			entry.last = stamp
			entry.group.Last = rec.Time
		}
		entry.group.Count++

		player := rec.Player
		if player == nil && len(rec.Frames) > 0 {
			player = rec.Frames[0].Player
		}
		if player != nil && *player >= 0 {
			entry.players[*player] = struct{}{}
		}
	}
	groups := make([]tracebackGroup, 0, len(byFingerprint))
	for _, entry := range byFingerprint {
		entry.group.DistinctPlayers = len(entry.players)
		groups = append(groups, entry.group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count == groups[j].Count {
			return groups[i].Fingerprint < groups[j].Fingerprint
		}
		return groups[i].Count > groups[j].Count
	})
	return groups
}

func printTracebackGroups(out io.Writer, groups []tracebackGroup, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(groups)
	}
	if len(groups) == 0 {
		_, err := fmt.Fprintln(out, "no matching fingerprinted MOO tracebacks")
		return err
	}
	for _, group := range groups {
		if _, err := fmt.Fprintf(out, "%s  count=%d first=%s last=%s distinct_players=%d error=%s\n",
			group.Fingerprint, group.Count, group.First, group.Last, group.DistinctPlayers, group.Error); err != nil {
			return err
		}
		for _, line := range strings.Split(group.Traceback, "\n") {
			if _, err := fmt.Fprintf(out, "      %s\n", line); err != nil {
				return err
			}
		}
	}
	return nil
}
