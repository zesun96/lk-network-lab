// Command lab runs isolated LiveKit network experiments and replay comparisons.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"lk-network-lab/internal/api"
	"lk-network-lab/internal/cases"
	"lk-network-lab/internal/library"
	"lk-network-lab/internal/physical"
	"lk-network-lab/internal/replay"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/runner"
	"lk-network-lab/internal/scenario"
)

const usage = `Usage: lab COMMAND [flags]

  serve      Run the loopback web application and experiment runner
  presets    List presets, or export one with -preset N
  validate   Check a plan and show its comparison fingerprint
  derive     Fit a plan to a trace, a trial or selected JSONL logs
  slots      Import per-direction packet delivery times into a scenario
  mesh-trace Export one or two media links for a private lk-mesh test
  run        Run one trial with a preset or -plan path
  compare    Compare JSON results from the same scenario

Use lab COMMAND -h for options. See docs/ for examples.`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := execute(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Print(err)
		os.Exit(1)
	}
}
func execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Println(usage)
		return flag.ErrHelp
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Println(usage)
		return nil
	case "presets":
		n := flags.Int("preset", -1, "Zero-based preset number")
		out := flags.String("out", "-", "JSON output or - for stdout")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		list := scenario.Presets()
		if *n == -1 {
			return save(*out, list)
		}
		if *n < 0 || *n >= len(list) {
			return errors.New("invalid preset number")
		}
		return save(*out, list[*n])
	case "validate":
		file := flags.String("plan", "-", "Scenario JSON or - for stdin")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		p, err := load(*file, 0)
		if err != nil {
			return err
		}
		fmt.Println(p.Fingerprint())
		return nil
	case "mesh-trace":
		file := flags.String("plan", "", "Scenario JSON or - for stdin")
		n := flags.Int("preset", 0, "Zero-based preset number when no plan is specified")
		primary := flags.String("primary", "", "Link for interconnect 1")
		backup := flags.String("backup", "", "Optional second link for interconnect 2 (default clean)")
		out := flags.String("out", "-", "Media-only JSON output or - for stdout")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("expected flags only")
		}
		p, err := load(*file, *n)
		if err != nil {
			return err
		}
		trace, err := p.Interconnect(*primary, *backup)
		if err != nil {
			return err
		}
		return save(*out, trace)
	case "slots":
		return slots(flags, args[1:])
	case "derive":
		return derive(flags, args[1:])
	case "run":
		b := buildFlags(flags)
		input := flags.String("plan", "", "Scenario JSON or - for stdin")
		n := flags.Int("preset", 0, "Zero-based preset when no plan is specified")
		out := flags.String("out", "-", "JSON report or - for stdout")
		gap := flags.Int64("max-gap-ms", 0, "Fail if a receiver gap exceeds this limit (0 disables)")
		check := flags.Bool("check", false, "Fail on missing receiver media or uncompleted reconnects")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		plan, err := load(*input, *n)
		if err != nil {
			return err
		}
		if err = b.Prepare(); err != nil {
			return err
		}
		run, err := runner.Run(ctx, *b, plan, func(p runner.Progress) {
			log.Printf("%s %d/%d ms  changes %d", p.Phase, p.Elapsed, plan.Duration, p.Applied)
		})
		if err != nil {
			return err
		}
		if err = save(*out, run); err != nil {
			return err
		}
		if *check && run.Truncated {
			return errors.New("incomplete trial telemetry")
		}
		for _, peer := range plan.Peers {
			q := run.Quality[peer.ID]
			if *gap > 0 && q.MaxFrameGap > *gap || *check && (q.Reconnects > q.Recovered || peer.Role != "publisher" && (!q.Flowing || q.Samples == 0)) {
				return fmt.Errorf("regression check failed for %s", peer.ID)
			}
		}
		return nil
	case "compare":
		out := flags.String("out", "-", "Comparison JSON or - for stdout")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		var list []result.Summary
		for _, name := range flags.Args() {
			data, err := read(name)
			if err != nil {
				return err
			}
			r, err := result.Decode(data)
			if err != nil {
				return err
			}
			list = append(list, r.Summary())
		}
		groups, err := result.Compare(list)
		if err != nil {
			return err
		}
		return save(*out, groups)
	case "serve":
		return serve(ctx, flags, args[1:])
	default:
		return errors.New(usage)
	}
}
func read(path string) ([]byte, error) {
	f := os.Stdin
	var err error
	if path != "-" {
		f, err = os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
	}
	data, err := io.ReadAll(io.LimitReader(f, result.MaxRunSize+1))
	if len(data) > result.MaxRunSize {
		return nil, errors.New("input exceeds 48 MiB")
	}
	return data, err
}
func save(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if path == "-" {
		_, err = os.Stdout.Write(data)
		return err
	}
	return os.WriteFile(path, data, 0600)
}
func load(file string, n int) (scenario.Plan, error) {
	if file != "" {
		data, err := read(file)
		if err != nil {
			return scenario.Plan{}, err
		}
		return scenario.Decode(data)
	}
	list := scenario.Presets()
	if n < 0 || n >= len(list) {
		return scenario.Plan{}, errors.New("invalid preset number")
	}
	return list[n], nil
}
func derive(f *flag.FlagSet, args []string) error {
	var opts replay.Options
	var sel replay.Selector
	f.BoolVar(&opts.EstimateInterruptions, "estimate-interruptions", false, "Try shorter interruptions based on paired reconnect events")
	f.BoolVar(&opts.Handoffs, "handoffs", false, "Model explicit Wi-Fi/cellular transitions as path and UDP port changes")
	f.IntVar(&opts.Step, "step-ms", 0, "Fit interval in milliseconds (0 chooses from observed sample cadence)")
	f.BoolVar(&opts.EstimateRate, "estimate-rate", false, "Use estimated available transport bandwidth as a rate cap")
	f.BoolVar(&opts.AlignClocks, "align-clocks", false, "Align each client to the collector using independent clock observations")
	f.StringVar(&sel.Room, "room", "", "Room SID for JSONL")
	f.StringVar(&sel.Peer, "peer", "", "Participant SID for JSONL, or peer ID for trial JSON")
	f.Int64Var(&sel.From, "from", 0, "JSONL window start in Unix milliseconds")
	f.Int64Var(&sel.To, "to", 0, "Exclusive JSONL window end in Unix milliseconds")
	input := f.String("in", "", "Observer trace, aligned group or completed lab report (- for stdin)")
	shared := f.Int("shared-kbps", 0, "Optional per-direction shared capacity for aligned group captures")
	logs := f.Bool("logs", false, "Read observer and LiveKit JSONL files from positional arguments")
	out := f.String("out", "-", "Scenario JSON or - for stdout")
	if err := f.Parse(args); err != nil {
		return err
	}
	var t replay.Trace
	if *input != "" {
		data, err := read(*input)
		if err != nil {
			return err
		}
		var kind struct {
			Format string `json:"format"`
		}
		if json.Unmarshal(data, &kind) != nil {
			return errors.New("expected trace JSON or trial report")
		}
		if kind.Format == "lk-traces-v1" {
			if *logs || f.NArg() != 0 || sel.Peer != "" || sel.Room != "" || sel.From != 0 || sel.To != 0 {
				return errors.New("an aligned capture already defines its participants and time window")
			}
			var group replay.Group
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			if err = decoder.Decode(&group); err != nil {
				return errors.New("invalid aligned capture fields")
			}
			p, err := replay.DeriveGroup(group, opts, *shared)
			if err != nil {
				return err
			}
			return save(*out, p)
		}
		if kind.Format == "" {
			run, err := result.Decode(data)
			if err != nil {
				return err
			}
			t, err = replay.FromRun(run, sel.Peer)
			if err != nil {
				return err
			}
		} else {
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&t) != nil {
				return errors.New("invalid capture fields")
			}
		}
	}
	if *shared != 0 {
		return errors.New("-shared-kbps requires an aligned group capture")
	}
	if *logs {
		if opts.AlignClocks {
			return errors.New("-align-clocks requires an Observer trace without merged logs")
		}
		if f.NArg() < 1 {
			return errors.New("provide at least one JSONL file")
		}
		var readers []io.Reader
		for _, name := range f.Args() {
			if name == "-" {
				readers = append(readers, os.Stdin)
				continue
			}
			file, err := os.Open(name)
			if err != nil {
				return err
			}
			defer file.Close()
			readers = append(readers, file)
		}
		raw, err := replay.Logs(sel, readers...)
		if err != nil {
			return err
		}
		if *input == "" {
			t = raw
		} else {
			if raw.Duration != t.Duration {
				return errors.New("log window and trace must have matching duration")
			}
			// A second source may add log markers, never duplicate RTP samples.
			for _, e := range raw.Rows {
				if e.Origin == "log" || e.Origin == "webhook" {
					t.Rows = append(t.Rows, e)
				}
			}
		}
	} else if f.NArg() != 0 {
		return errors.New("use -logs for JSONL files")
	}
	p, err := replay.Derive(t, opts)
	if err != nil {
		return err
	}
	return save(*out, p)
}
func buildFlags(f *flag.FlagSet) *runner.Build {
	var b runner.Build
	f.StringVar(&b.Name, "build", "current", "Build label")
	f.StringVar(&b.SFU, "sfu", "../lk-media-observer/bin/livekit-observed", "Path to LiveKit server")
	f.StringVar(&b.Browser, "browser", "firefox", "Firefox or Chromium executable")
	f.StringVar(&b.Script, "session", "dist/session.js", "Session bundle")
	return &b
}
func serve(ctx context.Context, f *flag.FlagSet, args []string) error {
	b := buildFlags(f)
	addr := f.String("addr", "127.0.0.1:18791", "Loopback HTTP address")
	enrollment := f.String("gateway-dir", os.Getenv("LK_LAB_GATEWAY_DIR"), "Optional private controller enrollment directory for the physical gateway")
	pve := f.String("pve-gateway-dir", os.Getenv("LK_LAB_PVE_DIR"), "Optional separate PVE controller identity")
	public := f.String("public-host", "", "Exact Host forwarded by the trusted observer")
	dir := f.String("state", "state/runs", "Directory for run reports, scenarios and regression cases")
	server := f.String("candidate-sfu", "", "Optional alternate server executable")
	session := f.String("candidate-session", "", "Optional alternate browser bundle")
	label := f.String("candidate-name", "candidate", "Alternate build label")
	if err := f.Parse(args); err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(*addr)
	number, e := strconv.Atoi(port)
	if err != nil || host != "127.0.0.1" || e != nil || number < 1 || number > 65535 {
		return errors.New("lab only listens on 127.0.0.1; publish it through the observer proxy")
	}
	if err = b.Prepare(); err != nil {
		return err
	}
	builds := []runner.Build{*b}
	if *server != "" || *session != "" {
		next := *b
		next.Name = *label
		if *server != "" {
			next.SFU = *server
		}
		if *session != "" {
			next.Script = *session
		}
		if err = next.Prepare(); err != nil {
			return err
		}
		if next.Name == b.Name || next.Revision == b.Revision {
			return errors.New("candidate needs a distinct label and a different server or bundle")
		}
		builds = append(builds, next)
	}
	history, err := result.Open(*dir)
	if err != nil {
		return err
	}
	scenarios, err := library.Open(filepath.Join(*dir, "scenarios"))
	if err != nil {
		return err
	}
	ctrl, err := physical.Open(filepath.Join(*dir, "physical"), *enrollment != "")
	if err != nil {
		return err
	}
	defer ctrl.Close()
	if *enrollment != "" {
		closeGateway, err := ctrl.Listen(ctx, *enrollment)
		if err != nil {
			return err
		}
		defer closeGateway()
	}
	incidents, err := cases.Open(filepath.Join(*dir, "cases"))
	if err != nil {
		return err
	}
	jobs := api.New(history, scenarios, builds).WithPhysical(ctrl).WithCases(incidents)
	if *pve != "" {
		vc, e := physical.OpenPVE(filepath.Join(*dir, "pve"), *pve, runner.VirtualSFU(b.SFU))
		if e != nil {
			return e
		}
		defer vc.Close()
		stopVirtual, e := vc.Listen(ctx, *pve)
		if e != nil {
			return e
		}
		defer stopVirtual()
		jobs.WithVirtual(vc)
	}
	defer jobs.Close()
	srv := &http.Server{Addr: *addr, Handler: jobs.Handler(*addr, *public), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	log.Printf("LiveKit Network Lab on http://%s", *addr)
	err = srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
