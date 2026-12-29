//go:build linux

// Command qa-kernel owns a private, bounded Linux network experiment. The
// service never runs ip, tc or nft in the host network namespace.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"lk-network-lab/internal/kernel"
	"lk-network-lab/internal/netem"
)

const (
	root = "/opt/lkq-kernel"

	runner = root + "/qa-kernel"
)

var activeTCP string

var fixedEnv = []string{"PATH=/usr/sbin:/usr/bin", "LANG=C", "HOME=/tmp", "GOMAXPROCS=3"}

func main() {
	role := flag.String("role", "service", "service, trial or endpoint")
	uid := flag.Int("uid", 0, "allowed unprivileged portal UID")
	check := flag.Bool("check-loss", false, "print the 3 percent loss, mean burst 4 calibration arguments without opening a socket")
	flag.Parse()
	if *check {
		if err := json.NewEncoder(os.Stdout).Encode(struct {
			Args      []string `json:"args"`
			ActiveTCP bool     `json:"activeTCP"`
		}{netem.Loss(3, 4), activeTCP == "enabled"}); err != nil {
			os.Exit(1)
		}
		return
	}
	var err error
	switch *role {
	case "service":
		err = serve(*uid)
	case "trial":
		err = trial()
	case "endpoint":
		err = endpoint()
	default:
		err = errors.New("invalid role")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func allowed(c net.Conn, uid int) bool {
	conn, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	var verified bool
	err = raw.Control(func(fd uintptr) {
		u, e := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		verified = e == nil && int(u.Uid) == uid
	})
	return err == nil && verified
}

// Each socket activation serves one preaccepted connection. systemd enforces
// MaxConnections=1 and destroys the service cgroup once the response is closed.
type single struct {
	net.Conn
	used bool
	once sync.Once
	done chan struct{}
}

func (l *single) Accept() (net.Conn, error) {
	if !l.used {
		l.used = true
		return l, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *single) Addr() net.Addr { return l.LocalAddr() }
func (l *single) Close() error {
	var err error
	l.once.Do(func() { err = l.Conn.Close(); close(l.done) })
	return err
}

func serve(uid int) error {
	if uid <= 0 || os.Getuid() != 0 {
		return errors.New("unprivileged portal UID and privileged service required")
	}
	c, err := net.FileConn(os.Stdin)
	if err != nil {
		return err
	}
	os.Stdin.Close()
	defer c.Close()
	if !allowed(c, uid) {
		return errors.New("socket peer denied")
	}
	l := &single{Conn: c, done: make(chan struct{})}
	s := http.Server{Handler: http.HandlerFunc(handle), ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 6 * time.Second, MaxHeaderBytes: 8192}
	s.SetKeepAlivesEnabled(false)
	if err := s.Serve(l); !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}
func decode(r io.Reader, q *kernel.Request) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(q); err != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid scenario body")
	}
	_, err := kernel.Compile(*q)
	return err
}

func handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" && r.URL.RequestURI() == "/idle" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != "POST" || r.URL.RequestURI() != "/run" {
		http.Error(w, "denied", 403)
		return
	}
	var q kernel.Request
	if decode(http.MaxBytesReader(w, r.Body, 1<<20), &q) != nil {
		http.Error(w, "invalid scenario", 400)
		return
	}
	if q.TCP && activeTCP != "enabled" {
		_ = json.NewEncoder(w).Encode(kernel.Result{Released: true, Error: "build with scripts/build-kernel.mjs to enable ICE/TCP"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(q.Scenario.Duration)*time.Millisecond+90*time.Second)
	defer cancel()
	data, _ := json.Marshal(q)
	// The trial runs as PID 1. Closing this PID namespace also closes all its
	// network and mount namespace references, including when the HTTP caller exits.
	c := exec.CommandContext(ctx, "/usr/bin/unshare", "--net", "--mount", "--pid", "--fork", "--kill-child=KILL", "--mount-proc", "--propagation", "private", "--", runner, "-role", "trial")
	c.Stdin = bytes.NewReader(data)
	c.Env = fixedEnv
	c.WaitDelay = 2 * time.Second
	c.Stderr = os.Stderr
	out, err := c.Output()
	var result kernel.Result
	if err != nil || json.Unmarshal(out, &result) != nil {
		result.Error = "isolated trial did not return a valid report"
	} else {
		// unshare has reaped PID 1 and the private mount tree has been released.
		result.Released = true
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func trial() error {
	if os.Getpid() != 1 || os.Getuid() != 0 {
		return errors.New("a private PID namespace is required")
	}
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Name != "lo" {
		return errors.New("expected an empty private network")
	}
	var q kernel.Request
	if err = decode(io.LimitReader(os.Stdin, 1<<20), &q); err != nil {
		return err
	}
	tree, _ := kernel.Compile(q)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(q.Scenario.Duration)*time.Millisecond+80*time.Second)
	defer cancel()
	t := newTrial(ctx, q, tree)
	var info unix.Utsname
	if unix.Uname(&info) == nil {
		t.result.Backend = "Linux " + unix.ByteSliceToString(info.Release[:]) + " · iproute2 / nftables"
	}
	if err := t.run(); err != nil {
		t.result.Error = err.Error()
	}
	return json.NewEncoder(os.Stdout).Encode(t.result)
}

func command(ctx context.Context, path string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, path, args...)
	c.Env = fixedEnv
	c.WaitDelay = 2 * time.Second
	return c
}

// Workers have no capabilities, supplementary groups or access to the portal
// credentials. The only variable fields passed to a child come from this binary.
func child(ctx context.Context, ns, path string, args ...string) *exec.Cmd {
	a := []string{"/usr/bin/setpriv", "--reuid=" + strconv.Itoa(65534), "--regid=65534", "--clear-groups", "--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", path}
	a = append(a, args...)
	if ns != "" {
		a = append([]string{"/usr/sbin/ip", "netns", "exec", ns}, a...)
	}
	return command(ctx, a[0], a[1:]...)
}
