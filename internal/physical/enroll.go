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
	"time"

	"lk-network-lab/internal/physmetrics"
	"lk-network-lab/internal/physnet"
)

type ControllerConfig struct {
	Listen string `json:"listen"`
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
	for i, name := range []string{"controller", "gateway"} {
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
	if err = persist(filepath.Join(dir, "controller", "controller.json"), ControllerConfig{addr}); err != nil {
		return err
	}
	var salt [32]byte
	rand.Read(salt[:])
	gw := GatewayConfig{Controller: "https://" + addr, Network: physnet.Config{Server: server, UDP: 17882, TCP: 17881, Ports: []physnet.Port{
		{ID: "a", Interface: "qa110", Subnet: "10.61.10.0/24"}, {ID: "b", Interface: "qa120", Subnet: "10.61.20.0/24"},
	}}, Metrics: physmetrics.Config{StationKey: hex.EncodeToString(salt[:])}}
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
	if r.Method != "POST" || r.URL.Path != "/v1/sync" || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
		http.NotFound(w, r)
		return
	}
	var hello Hello
	if decode(http.MaxBytesReader(w, r.Body, 1<<20), &hello) != nil {
		http.Error(w, "invalid telemetry", 400)
		return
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

func (c *Controller) Listen(ctx context.Context, dir string) (func(), error) {
	var cfg ControllerConfig
	if err := readJSON(filepath.Join(dir, "controller.json"), &cfg); err != nil {
		return nil, err
	}
	if _, err := privateAddress(cfg.Listen); err != nil {
		return nil, err
	}
	id, err := identity(dir, true)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", cfg.Listen)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: http.HandlerFunc(c.syncHTTP), TLSConfig: id, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 4 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 8 * time.Second, MaxHeaderBytes: 8192}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	go srv.ServeTLS(ln, "", "")
	return func() { stop(); srv.Close() }, nil
}
