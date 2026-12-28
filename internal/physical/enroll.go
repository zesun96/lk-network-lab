package physical

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"lk-network-lab/internal/physmetrics"
	"lk-network-lab/internal/physnet"
)

type ControllerConfig struct {
	Listen   string `json:"listen"`
	Source   string `json:"source,omitempty"`
	MediaUDP int    `json:"mediaUdp,omitempty"`
}
type GatewayConfig struct {
	Managed    bool               `json:"managed,omitempty"`
	Controller string             `json:"controller"`
	Enabled    bool               `json:"enabled"`
	Network    physnet.Config     `json:"network"`
	Metrics    physmetrics.Config `json:"metrics"`
}

func privateAddress(addr string) (netip.AddrPort, error) {
	a, err := netip.ParseAddrPort(addr)
	if err != nil || !a.Addr().Is4() || !(a.Addr().IsLoopback() || a.Addr().IsPrivate()) || a.Port() < 1024 {
		return a, errors.New("use one private IPv4 host and a port above 1023")
	}
	return a, nil
}

// Pair creates an offline trust root per installation. Only the two leaf
// identities and the public root are written to disk.
func Pair(dir, addr, server string) error {
	return pair(dir, ControllerConfig{Listen: addr}, server)
}

// PairPVE gives each disposable endpoint its own TLS identity. A client
// certificate for one peer cannot act as the gateway or the other peer.
func PairPVE(dir, addr, source string, udp int) error {
	cfg := ControllerConfig{Listen: addr, Source: source, MediaUDP: udp}
	if !cfg.validPVE() {
		return errors.New("provide the private lab address, PVE source IPv4 and a dedicated UDP port")
	}
	a, _ := privateAddress(addr)
	return pair(dir, cfg, a.Addr().String())
}

func (cfg ControllerConfig) validPVE() bool {
	a, e := privateAddress(cfg.Listen)
	if e != nil || !a.Addr().IsPrivate() || !validSource(cfg.Source) || a.Addr().String() == cfg.Source {
		return false
	}
	for _, n := range []int{int(a.Port()), cfg.MediaUDP} {
		if n < 1024 || n > 65535 || n == 8790 || n == 9443 || n == 9543 {
			return false
		}
	}
	return int(a.Port()) != cfg.MediaUDP
}

func validSource(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Is4() && ip.IsPrivate()
}

func pair(dir string, cfg ControllerConfig, server string) error {
	addr := cfg.Listen
	a, err := privateAddress(addr)
	if err != nil {
		return err
	}
	s, err := netip.ParseAddr(server)
	if err != nil || !s.Is4() || !s.IsPrivate() {
		return errors.New("use a private IPv4 QA media address")
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return errors.New("pairing needs a new private directory")
	}
	now := time.Now()
	cert := func(serial int64, name string) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(1, 0, 0), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}
	}
	root := cert(1, "Lab enrollment")
	root.IsCA = true
	root.KeyUsage = x509.KeyUsageCertSign
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	ca, err := x509.CreateCertificate(rand.Reader, root, root, pub, key)
	if err != nil {
		return err
	}
	identities := []string{"controller", "gateway"}
	if cfg.Source != "" {
		identities = append(identities, "peer-a", "peer-b")
	}
	for i, name := range identities {
		path := filepath.Join(dir, name)
		if err = os.Mkdir(path, 0700); err != nil {
			return err
		}
		tmpl := cert(int64(2+i), name)
		if name == "controller" {
			tmpl.IPAddresses = []net.IP{a.Addr().AsSlice()}
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		} else {
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		}
		pk, sk, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		leaf, err := x509.CreateCertificate(rand.Reader, tmpl, root, pk, key)
		if err != nil {
			return err
		}
		b, err := x509.MarshalPKCS8PrivateKey(sk)
		if err != nil {
			return err
		}
		for file, p := range map[string]*pem.Block{"ca.crt": {Type: "CERTIFICATE", Bytes: ca}, "device.crt": {Type: "CERTIFICATE", Bytes: leaf}, "device.key": {Type: "PRIVATE KEY", Bytes: b}} {
			if err = os.WriteFile(filepath.Join(path, file), pem.EncodeToMemory(p), 0600); err != nil {
				return err
			}
		}
	}
	if err = persist(filepath.Join(dir, "controller", "controller.json"), cfg); err != nil {
		return err
	}
	var salt [32]byte
	rand.Read(salt[:])
	gw := GatewayConfig{Controller: "https://" + addr, Network: physnet.Config{Server: server, UDP: 17882, TCP: 17881, Ports: []physnet.Port{
		{ID: "a", Interface: "qa110", Subnet: "10.61.10.0/24"}, {ID: "b", Interface: "qa120", Subnet: "10.61.20.0/24"},
	}}, Metrics: physmetrics.Config{StationKey: hex.EncodeToString(salt[:])}}
	if cfg.Source != "" {
		gw.Managed = true
		gw.Enabled = true
		gw.Network.UDP = cfg.MediaUDP
		gw.Network.TCP = 19449
		gw.Network.Bridge = &physnet.LinuxBridge{Device: "switch", Interface: "bridge0", Ports: []physnet.AccessPort{
			{Label: "P1", Interface: "access10", Home: "a", Allow: []string{"b"}},
			{Label: "P2", Interface: "access20", Home: "b", Allow: []string{"a"}},
		}}
	}
	return persist(filepath.Join(dir, "gateway", "gateway.json"), gw)
}

func readJSON(path string, out any) error {
	return readLimitedJSON(path, out, 1<<20)
}
func readLimitedJSON(path string, out any, limit int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > limit {
		return errors.New("invalid configuration file")
	}
	return decode(f, out)
}
func decode(r io.Reader, out any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected data after JSON")
	}
	return nil
}

// PeerIdentity loads only a peer credential, never the gateway key.
func PeerIdentity(dir, addr, id string) (*tls.Config, error) {
	if _, e := privateAddress(addr); e != nil || (id != "a" && id != "b") {
		return nil, errors.New("invalid virtual peer")
	}
	c, e := identity(dir, false)
	if e != nil {
		return nil, e
	}
	cert, e := x509.ParseCertificate(c.Certificates[0].Certificate[0])
	if e != nil || cert.Subject.CommonName != "peer-"+id {
		return nil, errors.New("incorrect peer certificate")
	}
	c.NextProtos = []string{"http/1.1"}
	return c, nil
}

func identity(dir string, server bool) (*tls.Config, error) {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "device.crt"), filepath.Join(dir, "device.key"))
	if err != nil {
		return nil, err
	}
	ca, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid enrollment CA")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}}
	if server {
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	} else {
		cfg.RootCAs = pool
	}
	return cfg, nil
}

func (c *Controller) syncHTTP(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		http.NotFound(w, r)
		return
	}
	role := r.TLS.VerifiedChains[0][0].Subject.CommonName
	if c.bench != nil && (role == "peer-a" || role == "peer-b") {
		c.servePeer(w, r, role[5:])
		return
	}
	if role != "gateway" || r.Method != "POST" || r.URL.Path != "/v1/sync" {
		http.NotFound(w, r)
		return
	}
	var hello Hello
	if decode(http.MaxBytesReader(w, r.Body, 1<<20), &hello) != nil {
		http.Error(w, "invalid telemetry", 400)
		return
	}
	if r.Header.Get("X-Lab-Burst-Model") == "gemodel" {
		hello.BurstModel = "gemodel"
	}
	// Older gateways omit these headers. Malformed timing must never
	// prevent cleanup acknowledgements or disrupt lease renewal.
	ms, e1 := strconv.ParseUint(r.Header.Get("X-Lab-Sync-Ms"), 10, 32)
	failures, e2 := strconv.ParseUint(r.Header.Get("X-Lab-Sync-Failures"), 10, 32)
	if e1 == nil && e2 == nil {
		hello.Control = &ControlTiming{Elapsed: uint32(ms), Failures: uint32(failures)}
	}
	d, err := c.Sync(hello)
	if err != nil {
		http.Error(w, "gateway not accepted", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(d)
}

type sourceListener struct {
	net.Listener
	allowed netip.Addr
}

func (s *sourceListener) Accept() (net.Conn, error) {
	for {
		conn, err := s.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if addr, ok := conn.RemoteAddr().(*net.TCPAddr); ok && addr.AddrPort().Addr().Unmap() == s.allowed {
			return conn, nil
		}
		conn.Close()
	}
}

func (c *Controller) Listen(ctx context.Context, dir string) (func(), error) {
	var cfg ControllerConfig
	if err := readJSON(filepath.Join(dir, "controller.json"), &cfg); err != nil {
		return nil, err
	}
	if _, err := privateAddress(cfg.Listen); err != nil {
		return nil, err
	}
	if (c.bench != nil) != (cfg.MediaUDP != 0) || (cfg.Source != "" && !validSource(cfg.Source)) || (c.bench != nil && !cfg.validPVE()) {
		return nil, errors.New("gateway enrollment does not match this workspace")
	}
	id, err := identity(dir, true)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", cfg.Listen)
	if err != nil {
		return nil, err
	}
	if cfg.Source != "" {
		ln = &sourceListener{Listener: ln, allowed: netip.MustParseAddr(cfg.Source)}
	}
	srv := &http.Server{Handler: http.HandlerFunc(c.syncHTTP), TLSConfig: id, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 4 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 8 * time.Second, MaxHeaderBytes: 8192}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	// WebSocket upgrades need HTTP/1.1. The peer credentials never enter
	// the browser-facing mux or the ordinary physical gateway.
	if c.bench != nil {
		srv.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){}
	}
	go srv.ServeTLS(ln, "", "")
	return func() { stop(); srv.Close() }, nil
}
