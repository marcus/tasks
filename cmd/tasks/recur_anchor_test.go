package main

import (
	"strings"
	"testing"
)

func TestCLIRecurrenceAnchorSettingClearingAndRoll(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	for _, args := range [][]string{{"recur", "Both stamps", ".+1m", "--anchor", "scheduled", "--json"}, {"done", "Both stamps", "--json"}} {
		result := runCLI(t, dir, args...)
		if result.status != 0 {
			t.Fatalf("%v: %d %s", args, result.status, result.stderr)
		}
	}
	row := recordFor(t, dir, "dddd0005")
	if row["scheduled"] != "2026-08-20" || row["deadline"] != "2026-09-05" || row["recur_anchor"] != "scheduled" {
		t.Fatal(row)
	}
	result := runCLI(t, dir, "recur", "Both stamps", ".+1m", "--anchor", "deadline")
	if result.status != 0 {
		t.Fatal(result.stderr)
	}
	if recordFor(t, dir, "dddd0005")["recur_anchor"] != nil {
		t.Fatal("deadline default was stored")
	}
	if result = runCLI(t, dir, "recur", "Both stamps", ".+1m", "--anchor", "scheduled"); result.status != 0 {
		t.Fatal(result.stderr)
	}
	result = runCLI(t, dir, "recur", "Both stamps", "off")
	if result.status != 0 || recordFor(t, dir, "dddd0005")["recur_anchor"] != nil {
		t.Fatal(result.stderr)
	}
}

func TestCLICaptureRecurAnchorAndPreview(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	result := runCLI(t, dir, "capture", "Anchored", "--scheduled", "2026-07-25", "--due", "2026-08-10", "--recur", ".+1m", "--recur-anchor", "scheduled", "--json")
	if result.status != 0 || !strings.Contains(result.stdout, `"recur_anchor":"scheduled"`) {
		t.Fatalf("%d %s %s", result.status, result.stdout, result.stderr)
	}
	preview := runUnchanged(t, dir, "recur", "Anchored", "--count", "2", "--json")
	if !strings.Contains(preview.stdout, `"anchor":"2026-07-25"`) {
		t.Fatal(preview.stdout)
	}
	for _, args := range [][]string{{"capture", "Orphan", "--recur-anchor", "scheduled"}, {"recur", "Anchored", "weekly", "--anchor", "bogus"}} {
		before := storeBytes(t, dir)
		result = runCLI(t, dir, args...)
		if result.status == 0 || before != storeBytes(t, dir) {
			t.Fatalf("%v: %+v", args, result)
		}
	}
}
