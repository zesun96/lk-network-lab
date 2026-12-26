package main

import (
	"bytes"
	"errors"
	"flag"

	"lk-network-lab/internal/scenario"
)

func slots(f *flag.FlagSet, args []string) error {
	file := f.String("plan", "", "Base scenario (defaults to clean two-peer plan)")
	link := f.String("link", "wifi", "Initial link to schedule")
	up := f.String("up", "", "Uplink delivery times in milliseconds, one per line")
	down := f.String("down", "", "Downlink delivery times in milliseconds, one per line")
	period := f.Int("period-ms", 0, "Repeat period or zero to play once")
	queue := f.Int("queue-ms", 250, "Maximum time a packet may wait for delivery")
	duration := f.Int("duration-ms", 0, "Optional scenario duration override")
	out := f.String("out", "-", "Output scenario or - for stdout")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *up == "" && *down == "" || *up == "-" && *down == "-" || *file == "-" && (*up == "-" || *down == "-") {
		return errors.New("specify at least one direction and use stdin only once")
	}
	p, err := load(*file, 1)
	if err != nil {
		return err
	}
	if *duration != 0 {
		p.Duration = *duration
	}
	found := false
	for i, l := range p.Links {
		if *link != l.ID {
			continue
		}
		found = true
		for _, a := range []struct {
			file string
			p    *scenario.Profile
		}{{*up, &p.Links[i].Up}, {*down, &p.Links[i].Down}} {
			if a.file == "" {
				continue
			}
			b, err := read(a.file)
			if err != nil {
				return err
			}
			o, err := scenario.ReadOpportunities(bytes.NewReader(b), *period)
			if err != nil {
				return err
			}
			a.p.Rate = 0
			a.p.Queue = *queue
			a.p.Opportunities = o
		}
	}
	if !found {
		return errors.New("unknown link")
	}
	if err = p.Validate(); err != nil {
		return err
	}
	return save(*out, p)
}
