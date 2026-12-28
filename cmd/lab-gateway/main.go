// Command lab-gateway enrolls, validates and runs an isolated QA gateway.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"lk-network-lab/internal/physnet"

	"lk-network-lab/internal/physical"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := execute(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func execute(ctx context.Context, args []string) error {
	const usage = "usage: lab-gateway pair|validate|check|serve|cleanup [options]"
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	if args[0] == "pair" {
		dir := f.String("out", "state/enrollment", "New directory for the two private enrollment bundles")
		addr := f.String("controller", "", "Private controller IPv4 address and port")
		server := f.String("sfu", "", "Private QA SFU IPv4 address")
		source := f.String("pve-source", "", "Private IPv4 of the PVE uplink (issue two virtual endpoint certificates)")
		udp := f.Int("pve-udp", 19448, "Dedicated PVE SFU UDP port")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(usage)
		}
		if *source != "" {
			if *server != "" {
				return errors.New("the PVE SFU runs on the controller host; omit -sfu")
			}
			return physical.PairPVE(*dir, *addr, *source, *udp)
		}
		return physical.Pair(*dir, *addr, *server)
	}
	dir := f.String("dir", "/etc/lk-gateway", "Directory containing the private gateway identity and gateway.json")
	state := f.String("state", "/var/lib/lk-gateway", "Dedicated recovery directory")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New(usage)
	}
	if args[0] == "cleanup" {
		// A lost credential must never prevent local recovery.
		recovery, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		return physnet.Recover(recovery, *state)
	}
	g, err := physical.LoadGateway(*dir, *state)
	if err != nil {
		return err
	}
	switch args[0] {
	case "validate":
		fmt.Println("Gateway configuration and identity loaded")
		return nil
	case "check":
		return g.Check(ctx)
	case "serve":
		return g.Run(ctx)
	default:
		return errors.New(usage)
	}
}
