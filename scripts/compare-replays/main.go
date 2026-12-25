// Command compare-replays compares matched workflow observations from stdin.
// It accepts JSON lines and verbose Go test logs with a delegation_replay marker.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
)

type measurements struct {
	Cost        *int64 `json:"cost_micros"`
	Calls       *int64 `json:"calls"`
	First       *int64 `json:"first_result_us"`
	Duration    *int64 `json:"duration_us"`
	Input       *int64 `json:"input_tokens"`
	Output      *int64 `json:"output_tokens"`
	Cache       *int64 `json:"cache_read_tokens"`
	Rework      *int64 `json:"rework"`
	Effects     *int64 `json:"side_effects"`
	CacheWrites *int64 `json:"cache_write_tokens"`
	FirstByte   *int64 `json:"first_byte_us"`
}

// A partial sum would hide missing provider usage.
func (m *measurements) add(s measurements, first bool) error {
	var err error
	sum := func(total, value *int64) *int64 {
		if value == nil {
			return nil
		}
		if *value < 0 {
			err = errors.New("negative observation")
			return nil
		}
		if first {
			return value
		}
		if total == nil {
			return nil
		}
		if *total > math.MaxInt64-*value {
			err = errors.New("total exceeds int64")
			return nil
		}
		*total += *value
		return total
	}
	m.Cost = sum(m.Cost, s.Cost)
	m.Calls = sum(m.Calls, s.Calls)
	m.First = sum(m.First, s.First)
	m.Duration = sum(m.Duration, s.Duration)
	m.Input = sum(m.Input, s.Input)
	m.Output = sum(m.Output, s.Output)
	m.Cache = sum(m.Cache, s.Cache)
	m.Rework = sum(m.Rework, s.Rework)
	m.Effects = sum(m.Effects, s.Effects)
	m.CacheWrites = sum(m.CacheWrites, s.CacheWrites)
	m.FirstByte = sum(m.FirstByte, s.FirstByte)
	return err
}

type sample struct {
	Scenario string `json:"scenario"`
	Trial    string `json:"trial"`
	Strategy string `json:"strategy"`
	Model    string `json:"model"`
	Worker   string `json:"worker_model"`
	Passed   *bool  `json:"passed"`
	Currency string `json:"currency"`
	measurements
	Missed           int `json:"missed"`
	WrongBranch      int `json:"wrong_branch"`
	DuplicateEffects int `json:"duplicate_effects"`
	WrongDeliveries  int `json:"wrong_deliveries"`
}

type totals struct {
	Strategy string   `json:"strategy"`
	Tasks    int      `json:"tasks"`
	Passed   int      `json:"passed"`
	Failed   []string `json:"failed,omitempty"`
	measurements
	Currency string   `json:"currency,omitempty"`
	PerPass  *float64 `json:"cost_micros_per_pass"`
}

func (t *totals) add(s sample) error {
	if s.Passed == nil || s.Scenario == "" || s.Strategy == "" || (s.Cost != nil && s.Currency == "") {
		return errors.New("need scenario, strategy, passed and a currency for reported costs")
	}
	if min(s.Missed, s.WrongBranch, s.DuplicateEffects, s.WrongDeliveries) < 0 {
		return errors.New("negative failure count")
	}
	if s.Currency != "" {
		if t.Currency != "" && t.Currency != s.Currency {
			return errors.New("mixed currencies")
		}
		t.Currency = s.Currency
	}
	if err := t.measurements.add(s.measurements, t.Tasks == 0); err != nil {
		return err
	}
	t.Tasks++
	if *s.Passed && s.Missed == 0 && s.WrongBranch == 0 && s.DuplicateEffects == 0 && s.WrongDeliveries == 0 {
		t.Passed++
	} else {
		t.Failed = append(t.Failed, strings.TrimSuffix(s.Scenario+"/"+s.Trial, "/"))
	}
	return nil
}

func compare(input io.Reader) ([]totals, error) {
	type key struct{ scenario, trial string }
	rows := map[string]*totals{}
	cases := map[key]map[string]bool{}
	reader := bufio.NewReader(input)
	for {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			if _, raw, found := strings.Cut(line, "delegation_replay "); found {
				line = strings.TrimSpace(raw)
				if !strings.HasPrefix(line, "{") {
					return nil, errors.New("invalid delegation_replay sample")
				}
			}
		}
		if strings.HasPrefix(line, "{") {
			var s sample
			if e := json.Unmarshal([]byte(line), &s); e != nil {
				return nil, e
			}
			id := key{s.Scenario, s.Trial}
			group := s.Strategy
			if s.Model != "" {
				group += " " + s.Model
			}
			if s.Worker != "" {
				group += " + " + s.Worker
			}
			if cases[id] == nil {
				cases[id] = map[string]bool{}
			}
			if cases[id][group] {
				return nil, fmt.Errorf("duplicate trial %v for %s", id, group)
			}
			cases[id][group] = true
			if rows[group] == nil {
				rows[group] = &totals{Strategy: group}
			}
			if e := rows[group].add(s); e != nil {
				return nil, e
			}
		}
		if err == io.EOF {
			break
		}
	}
	if len(rows) < 2 {
		return nil, errors.New("need at least two strategies")
	}
	var names []string
	for name := range rows {
		names = append(names, name)
	}
	slices.Sort(names)
	var results []totals
	var currency string
	for _, name := range names {
		t := rows[name]
		if t.Tasks != len(cases) {
			return nil, fmt.Errorf("unmatched observations for %s", name)
		}
		if t.Currency != "" {
			if currency != "" && currency != t.Currency {
				return nil, errors.New("mixed currencies")
			}
			currency = t.Currency
		}
		if t.Cost != nil && t.Passed > 0 {
			value := float64(*t.Cost) / float64(t.Passed)
			t.PerPass = &value
		}
		results = append(results, *t)
	}
	return results, nil
}

func main() {
	results, err := compare(os.Stdin)
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(results)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
