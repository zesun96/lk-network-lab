package runner

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type process struct {
	cmd       *exec.Cmd
	done      chan struct{}
	diagnosis string
}

// Only retain a fixed failure category. Child output may include tokens or SDP.
func (p *process) Write(data []byte) (int, error) {
	for _, kind := range []string{"address already in use", "permission denied", "panic:", "fatal error:", "failed to parse", "cannot assign requested address", "too many open files"} {
		if bytes.Contains(data, []byte(kind)) {
			p.diagnosis = kind
			break
		}
	}
	return len(data), nil
}
func (p *process) failure(reason string) error {
	<-p.done
	hint := ""
	if p.diagnosis != "" {
		hint = " (" + p.diagnosis + ")"
	}
	return fmt.Errorf("%s: %s%s", reason, p.cmd.ProcessState.String(), hint)
}
func launch(cmd *exec.Cmd) (*process, error) {
	isolate(cmd)
	p := &process{cmd: cmd, done: make(chan struct{})}
	if cmd.Stderr == nil {
		cmd.Stderr = p
	}
	cmd.WaitDelay = time.Second
	started := make(chan error, 1)
	go func() {
		// Linux sends Pdeathsig when the creating thread exits. Keep that
		// thread alive while waiting, including between network requests.
		if runtime.GOOS == "linux" {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
		}
		defer close(p.done)
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		release, err := trackChild(cmd.Process)
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			started <- fmt.Errorf("could not supervise child process: %w", err)
			return
		}
		defer release()
		started <- nil
		_ = cmd.Wait()
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	return p, nil
}

// StartFixture gives integration tests the same process isolation and
// supervised cleanup as lab sessions. Always call the returned stop function.
func StartFixture(cmd *exec.Cmd) (func(), error) {
	p, err := launch(cmd)
	if err != nil {
		return nil, err
	}
	return p.close, nil
}

func (p *process) close() {
	select {
	case <-p.done:
		return
	default:
	}
	terminate(p.cmd)
	<-p.done
}

func envWithoutSecrets(extra ...string) []string {
	var env []string
	for _, s := range os.Environ() {
		k, _, _ := strings.Cut(s, "=")
		if strings.HasPrefix(k, "LIVEKIT_") || strings.HasPrefix(k, "OBSERVER_") || strings.HasPrefix(k, "LAB_") || strings.HasPrefix(k, "QA_") || strings.HasPrefix(k, "CLICKHOUSE_") || strings.HasPrefix(k, "GF_") {
			continue
		}
		env = append(env, s)
	}
	return append(env, extra...)
}

func sfuPorts() (int, int, error) {
	http, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return 0, 0, err
	}
	defer http.Close()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return 0, 0, err
	}
	defer udp.Close()
	return http.Addr().(*net.TCPAddr).Port, udp.LocalAddr().(*net.UDPAddr).Port, nil
}

func launchSFU(bin string, http, udp int, s *session, secret string) (*process, error) {
	config := fmt.Sprintf(`port: %d
bind_addresses: ["127.0.0.1"]
rtc:
  node_ip: 127.0.0.1
  use_external_ip: false
  udp_port: %d
  tcp_port: 0
  enable_loopback_candidate: true
  ips:
    includes: ["127.0.0.1/32"]
keys:
  %s: %s
logging:
  level: warn
  json: true
`, http, udp, testKey, secret)
	cmd := exec.Command(bin)
	cmd.Env = envWithoutSecrets("LIVEKIT_CONFIG="+config, "OBSERVER_URL="+s.url, "OBSERVER_INGEST_KEY="+s.sfuKey)
	return launch(cmd)
}

func launchBrowser(bin, url string) (*process, func(), error) {
	firefox := strings.Contains(strings.ToLower(filepath.Base(bin)), "firefox")
	parent := ""
	if firefox && runtime.GOOS == "linux" {
		home, _ := os.UserHomeDir()
		if dir := filepath.Join(home, "snap", "firefox", "common"); home != "" {
			if _, err := os.Stat(dir); err == nil {
				parent = dir
			}
		}
	}
	dir, err := os.MkdirTemp(parent, "lk-lab-profile-")
	if err != nil {
		return nil, nil, err
	}
	remove := func() {
		for i := 0; i < 6; i++ {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	args := []string{"--headless=new", "--user-data-dir=" + dir, "--no-first-run", "--disable-sync", "--disable-background-networking", "--disable-component-update", "--disable-default-apps", "--disable-background-timer-throttling", "--disable-renderer-backgrounding", "--disable-extensions", "--mute-audio", "--autoplay-policy=no-user-gesture-required", "--no-proxy-server", url}
	if firefox {
		settings := `user_pref("media.peerconnection.ice.loopback", true);
user_pref("media.autoplay.default", 0);
user_pref("network.proxy.type", 0);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.healthreport.uploadEnabled", false);
user_pref("toolkit.telemetry.enabled", false);
user_pref("browser.startup.page", 0);
user_pref("browser.newtabpage.enabled", false);
user_pref("network.captive-portal-service.enabled", false);
user_pref("network.connectivity-service.enabled", false);
user_pref("app.update.auto", false);
user_pref("browser.sessionstore.resume_from_crash", false);
user_pref("browser.tabs.warnOnClose", false);
`
		if err := os.WriteFile(filepath.Join(dir, "user.js"), []byte(settings), 0600); err != nil {
			remove()
			return nil, nil, err
		}
		args = []string{"--headless", "--no-remote", "--profile", dir, url}
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = envWithoutSecrets()
	p, err := launch(cmd)
	if err != nil {
		remove()
		return nil, nil, err
	}
	return p, func() { p.close(); remove() }, nil
}
