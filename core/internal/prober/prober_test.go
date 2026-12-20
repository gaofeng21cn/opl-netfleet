package prober

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

func TestLoadDefaultProbesV1(t *testing.T) {
	pkg, err := LoadDefaultPackage()
	if err != nil {
		t.Fatalf("default probes invalid: %v", err)
	}
	if len(pkg.Probes) < 6 {
		t.Fatalf("expected >= 6 default probes, got %d", len(pkg.Probes))
	}
}

func TestMergePackagePatchesBuiltinProbeSettings(t *testing.T) {
	base, err := LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	for _, tc := range []policy.ServiceProbe{
		{ID: "ai-gemini", Kind: "builtin", Enabled: &disabled},
		{ID: "ai-openai", Kind: "builtin", Mode: "advisory", TimeoutMS: 14000},
		{ID: "ai-claude", Kind: "builtin", Mode: "required"},
		{ID: "disney-region", Kind: "builtin", Label: "Disney+ 资格", TimeoutMS: 15000},
		{ID: "gmail-imap", Kind: "builtin", Label: "Gmail IMAP 覆写", TimeoutMS: 16000},
		{ID: "disney-region", Kind: "disney_region", Mode: "advisory"},
		{ID: "netflix-region", Kind: "netflix_region", Mode: "advisory"},
		{ID: "ai-gemini", Kind: "http", Mode: "advisory"},
		{ID: "ai-gemini", Kind: "http", Mode: "required", TimeoutMS: 6000, URL: "https://generativelanguage.googleapis.com/v1beta/models?key=netfleet-probe", ExpectedStatus: 400, ExpectedBodyContains: "API_KEY_INVALID"},
		{ID: "gmail-imap", Kind: "tls", Mode: "advisory"},
	} {
		t.Run(tc.ID+"/"+tc.Kind, func(t *testing.T) {
			want := append([]ProbeSpec(nil), base.Probes...)
			found := false
			for i, sp := range want {
				if sp.ID != tc.ID {
					continue
				}
				found = true
				if tc.Enabled != nil {
					sp.Enabled = tc.Enabled
				}
				if tc.Mode != "" {
					sp.Mode = tc.Mode
				}
				if tc.TimeoutMS != 0 {
					sp.TimeoutMS = tc.TimeoutMS
				}
				if tc.Label != "" {
					sp.Label = tc.Label
				}
				want[i] = sp
				break
			}
			if !found {
				t.Fatalf("fixture is missing probe %s", tc.ID)
			}
			got := MergePackage(base, []policy.ServiceProbe{tc})
			if err := ValidatePackage(got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Probes, want) {
				t.Fatalf("override %+v changed probe definitions or failed to apply settings", tc)
			}
		})
	}
	unknown := policy.ServiceProbe{ID: "unknown-builtin", Kind: "builtin", Service: "gemini", Mode: "required"}
	got := MergePackage(base, []policy.ServiceProbe{unknown})
	if err := ValidatePackage(got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, base) {
		t.Fatal("unknown builtin override changed the package")
	}
}

func TestMergePackageReplacesProbeWithCustomTarget(t *testing.T) {
	base, err := LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	got := MergePackage(base, []policy.ServiceProbe{
		{ID: "disney-region", Kind: "http", Service: "openai", Mode: "required", URL: "https://example.invalid/probe"},
		{ID: "gmail-imap", Kind: "tls", Service: "gemini", Mode: "required", Host: "example.invalid", Port: 443},
	})
	if err := ValidatePackage(got); err != nil {
		t.Fatal(err)
	}
	for _, sp := range got.Probes {
		switch sp.ID {
		case "disney-region":
			if sp.Service != "openai" || len(sp.HTTPSteps) != 1 || sp.HTTPSteps[0].URL != "https://example.invalid/probe" {
				t.Fatalf("expected complete HTTP replacement, got %+v", sp)
			}
		case "gmail-imap":
			if sp.Service != "gemini" || sp.TLSStep == nil || sp.TLSStep.Host != "example.invalid" || sp.TLSStep.Port != 443 {
				t.Fatalf("expected complete TLS replacement, got %+v", sp)
			}
		}
	}
}

func TestDeclarativeDisneyNetflixGeminiAndTLS(t *testing.T) {
	pkg, err := LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ProbeSpec{}
	for _, p := range pkg.Probes {
		byID[p.ID] = p
	}

	// Disney+ bootstrap, device registration, and token exchange.
	var disneyRestricted atomic.Bool
	var disneyBlocked atomic.Bool
	var disneyRedirect atomic.Bool
	var missingAssertion atomic.Bool
	var missingCountry atomic.Bool
	var exchangeCalls atomic.Int32
	disneySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/home":
			if disneyRedirect.Load() {
				w.Header().Set("Location", "https://www.disneyplus.com/preview/?reason=geo")
				w.WriteHeader(http.StatusFound)
				return
			}
			_, _ = w.Write([]byte(`<html><script id="app-config">{"sdk":{"bootstrapConfiguration":{"clientApiKey":"key-xyz"}}}</script></html>`))
		case "/graphql":
			if r.Header.Get("Authorization") != "Bearer key-xyz" {
				http.Error(w, "missing bearer", http.StatusUnauthorized)
				return
			}
			if disneyRestricted.Load() {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"extensions":{"sdk":{"session":{"inSupportedLocation":false,"location":{"countryCode":"HK"}}}},"errors":[{"extensions":{"code":"forbidden-location"}}]}`))
				return
			}
			if missingAssertion.Load() {
				_, _ = w.Write([]byte(`{"extensions":{"sdk":{"session":{"inSupportedLocation":true,"location":{"countryCode":"JP"}}}}}`))
				return
			}
			if missingCountry.Load() {
				_, _ = w.Write([]byte(`{"data":{"registerDevice":{"grant":{"assertion":"device-assertion"}}},"extensions":{"sdk":{"session":{"inSupportedLocation":true}}}}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"registerDevice":{"grant":{"assertion":"device-assertion"}}},"extensions":{"sdk":{"session":{"inSupportedLocation":true,"location":{"countryCode":"JP"}}}}}`))
		case "/token":
			exchangeCalls.Add(1)
			if r.Method != http.MethodPost || !strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") ||
				r.Header.Get("Authorization") != "Bearer key-xyz" ||
				r.FormValue("subject_token") != "device-assertion" ||
				r.FormValue("grant_type") != "urn:ietf:params:oauth:grant-type:token-exchange" {
				http.Error(w, "invalid exchange request", http.StatusBadRequest)
				return
			}
			if disneyBlocked.Load() {
				_, _ = w.Write([]byte(`{"errors":[{"extensions":{"code":"forbidden-location"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"token"}`))
		}
	}))
	defer disneySrv.Close()

	dSpec := byID["disney-region"]
	dSpec.HTTPSteps[0].URL = disneySrv.URL + "/home"
	dSpec.HTTPSteps[1].URL = disneySrv.URL + "/graphql"
	dSpec.HTTPSteps[2].URL = disneySrv.URL + "/token"

	res, err := (ProbeExecutor{}).Run(context.Background(), dSpec)
	if err != nil || res.State != Passed || res.Country != "JP" {
		t.Fatalf("disney supported failed: %+v err=%v", res, err)
	}
	disneyRestricted.Store(true)
	res, err = (ProbeExecutor{}).Run(context.Background(), dSpec)
	if err != nil || res.State != Denied || res.Reason != "disney_location_restricted" {
		t.Fatalf("disney restricted failed: %+v err=%v", res, err)
	}
	disneyRestricted.Store(false)
	disneyBlocked.Store(true)
	res, err = (ProbeExecutor{}).Run(context.Background(), dSpec)
	if err != nil || res.State != Denied || res.Reason != "disney_ip_blocked" {
		t.Fatalf("disney token exchange denial failed: %+v err=%v", res, err)
	}
	for _, tc := range []struct {
		name string
		omit *atomic.Bool
	}{
		{"assertion", &missingAssertion},
		{"country", &missingCountry},
	} {
		tc.omit.Store(true)
		before := exchangeCalls.Load()
		res, err := (ProbeExecutor{}).Run(context.Background(), dSpec)
		tc.omit.Store(false)
		if err != nil || res.State != Unknown || !strings.Contains(res.Reason, tc.name) || exchangeCalls.Load() != before {
			t.Fatalf("missing %s must stop before token exchange: %+v err=%v", tc.name, res, err)
		}
	}
	disneyRedirect.Store(true)
	res, err = (ProbeExecutor{}).Run(context.Background(), dSpec)
	if err != nil || res.State != Denied {
		t.Fatalf("disney 302 redirect failed: %+v err=%v", res, err)
	}

	// Netflix multi-step stop-on-match & NSEZ-403 denial.
	var nfDenied atomic.Bool
	nfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if nfDenied.Load() {
			_, _ = w.Write([]byte("NSEZ-403 unavailable"))
			return
		}
		if r.URL.Path == "/title/70143836" {
			http.Redirect(w, r, "/sg/title/70143836", http.StatusFound)
			return
		}
		if r.URL.Path == "/sg/title/70143836" {
			_, _ = w.Write([]byte("<title>Breaking Bad</title>"))
		}
	}))
	defer nfSrv.Close()

	nSpec := byID["netflix-region"]
	nSpec.HTTPSteps[0].URL = nfSrv.URL + "/title/70143836"
	nSpec.HTTPSteps[0].Extract[0].Pattern = `https?://[^/]+/([a-z]{2})/title/`
	nSpec.HTTPSteps[1].URL = nfSrv.URL + "/title/80027042"
	nSpec.HTTPSteps[2].URL = nfSrv.URL + "/title/70202589"
	res, _ = (ProbeExecutor{}).Run(context.Background(), nSpec)
	if res.State != Passed || res.Country != "SG" {
		t.Fatalf("netflix passed failed: %+v", res)
	}
	nfDenied.Store(true)
	res, _ = (ProbeExecutor{}).Run(context.Background(), nSpec)
	if res.State != Denied {
		t.Fatalf("netflix denied failed: %+v", res)
	}

	// TLS handshake probe against real local TLS server.
	tlsLn, pool := startTestTLSServer(t)
	defer tlsLn.Close()
	_, portStr, _ := net.SplitHostPort(tlsLn.Addr().String())
	var port int
	_, _ = fmt.Sscan(portStr, &port)
	tlsSpec := ProbeSpec{
		ID: "tls-check", Service: "gmail", Mode: "required", Kind: "tls",
		TLSStep: &TLSStep{Host: "127.0.0.1", Port: port, SNI: "localhost", VerifyCert: true},
	}
	tlsExec := ProbeExecutor{Client: &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}}
	res, _ = tlsExec.Run(context.Background(), tlsSpec)
	if res.State != Passed || res.TLSVerified == nil || !*res.TLSVerified {
		t.Fatalf("verified TLS probe failed: %+v", res)
	}
	// Without RootCA, verify_cert=true must yield unknown rather than passed.
	resFail, _ := (ProbeExecutor{}).Run(context.Background(), tlsSpec)
	if resFail.State != Unknown {
		t.Fatalf("untrusted TLS should fail closed to unknown, got %+v", resFail)
	}
}

func TestLayer1BoundedConcurrencyAndExhaustedSkip(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var seenMu sync.Mutex
	perProvActive := map[string]int{}
	maxPerProv := map[string]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sec123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		cur := inFlight.Add(1)
		for {
			old := maxInFlight.Load()
			if cur <= old || maxInFlight.CompareAndSwap(old, cur) {
				break
			}
		}
		rawName, _ := url.PathUnescape(r.URL.Path)
		pid := "p1"
		if strings.Contains(rawName, "/p2/") || strings.Contains(rawName, "[p2]") {
			pid = "p2"
		}
		seenMu.Lock()
		perProvActive[pid]++
		if perProvActive[pid] > maxPerProv[pid] {
			maxPerProv[pid] = perProvActive[pid]
		}
		seenMu.Unlock()

		time.Sleep(25 * time.Millisecond)

		seenMu.Lock()
		perProvActive[pid]--
		seenMu.Unlock()
		inFlight.Add(-1)
		_ = json.NewEncoder(w).Encode(map[string]int{"delay": 42})
	}))
	defer srv.Close()

	nodes := []Node{}
	for i := 0; i < 6; i++ {
		nodes = append(nodes, Node{ProviderID: "p1", Name: fmt.Sprintf("n%d", i), UID: fmt.Sprintf("u1-%d", i), Role: "primary", RegionID: "jp"})
		nodes = append(nodes, Node{ProviderID: "p2", Name: fmt.Sprintf("n%d", i), UID: fmt.Sprintf("u2-%d", i), Role: "primary", RegionID: "sg"})
	}
	nodes = append(nodes, Node{ProviderID: "p3", Name: "ex", UID: "u3-ex", Role: "primary", RegionID: "us", QuotaState: "exhausted"})

	tbl := NewHealthTable()
	err := RunLayer1(context.Background(), srv.Client(), srv.URL, nodes, Layer1Config{
		GlobalConcurrency: 4, PerProviderConcurrency: 2, Secret: "sec123",
	}, tbl, nil)
	if err != nil {
		t.Fatal(err)
	}
	if maxInFlight.Load() > 4 {
		t.Fatalf("exceeded global limit: %d", maxInFlight.Load())
	}
	if maxPerProv["p1"] > 2 || maxPerProv["p2"] > 2 {
		t.Fatalf("exceeded per-provider limit: %+v", maxPerProv)
	}
	if _, ok := tbl.Get("u3-ex"); ok {
		t.Fatalf("exhausted provider node should have been skipped")
	}
}

func TestDebounceAndUnknownRetry(t *testing.T) {
	tbl := NewHealthTable()
	now := time.Unix(1_700_000_000, 0)
	dp := DebouncePolicy{
		SelectionTTL:      1800 * time.Second,
		DeniedCooldown:    300 * time.Second,
		UnknownBackoff:    30 * time.Second,
		UnknownRetryDelay: 10 * time.Millisecond,
		UnknownGraceLimit: 1,
		Now:               func() time.Time { return now },
	}
	k := QualificationKey{PolicySHA: "p", ProviderDigest: "d", ServiceID: "gemini", NodeUID: "n1", ProbeVersion: "1"}
	var calls int
	res, err := tbl.EvaluateCandidate(context.Background(), k, true, dp, func(context.Context) (QualificationResult, error) {
		calls++
		if calls == 1 {
			return QualificationResult{State: Unknown, Reason: "transient_500"}, nil
		}
		return QualificationResult{State: Passed, Reason: "ok"}, nil
	})
	if err != nil || calls != 2 || res.State != Passed {
		t.Fatalf("expected 1 retry for in-use unknown -> passed, got calls=%d res=%+v err=%v", calls, res, err)
	}

	// Denied cooldown prevents re-probing non-in-use candidate within 300s.
	k2 := QualificationKey{PolicySHA: "p", ProviderDigest: "d", ServiceID: "gemini", NodeUID: "n2", ProbeVersion: "1"}
	calls = 0
	res, _ = tbl.EvaluateCandidate(context.Background(), k2, false, dp, func(context.Context) (QualificationResult, error) {
		calls++
		return QualificationResult{State: Denied, Reason: "geo_blocked"}, nil
	})
	if res.State != Denied || calls != 1 {
		t.Fatalf("expected denied, got %+v", res)
	}
	res2, _ := tbl.EvaluateCandidate(context.Background(), k2, false, dp, func(context.Context) (QualificationResult, error) {
		calls++
		return QualificationResult{State: Passed}, nil
	})
	if calls != 1 || res2.State != Denied {
		t.Fatalf("expected 300s cooldown hit, calls=%d res=%+v", calls, res2)
	}
	now = now.Add(301 * time.Second)
	res3, _ := tbl.EvaluateCandidate(context.Background(), k2, false, dp, func(context.Context) (QualificationResult, error) {
		calls++
		return QualificationResult{State: Passed}, nil
	})
	if calls != 2 || res3.State != Passed {
		t.Fatalf("expected cooldown expiry, calls=%d res=%+v", calls, res3)
	}
}

func startTestTLSServer(t *testing.T) (net.Listener, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	tlsCert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{tlsCert}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = conn.(*tls.Conn).Handshake()
			}(c)
		}
	}()
	return ln, pool
}

func TestSSHProbe(t *testing.T) {
	// 1. Direct SSH server expecting client identification banner first (RFC 4253 / first-packet proxy safe).
	startSSHServer := func(mode string) (string, int, func()) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					_ = c.SetDeadline(time.Now().Add(2 * time.Second))
					if mode == "eof" {
						return
					}
					br := bufio.NewReader(c)
					line, rerr := br.ReadString('\n')
					if rerr != nil || !strings.HasPrefix(line, "SSH-2.0-") {
						return
					}
					switch mode {
					case "ssh":
						_, _ = io.WriteString(c, "Welcome notice\r\nSSH-2.0-OpenSSH_9.6p1\r\n")
					case "http":
						_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n")
					}
				}(conn)
			}
		}()
		host, portStr, _ := net.SplitHostPort(ln.Addr().String())
		var port int
		_, _ = fmt.Sscan(portStr, &port)
		return host, port, func() { _ = ln.Close() }
	}

	sshHost, sshPort, stopSSH := startSSHServer("ssh")
	defer stopSSH()

	// MergePackage + ValidatePackage integration.
	merged := MergePackage(ProbePackage{
		Schema: "opl-netfleet-probes.v1", Version: "1.0.0",
		Probes: []ProbeSpec{{ID: "gmail-imap", Service: "gmail", Mode: "required", Kind: "tls", TLSStep: &TLSStep{Host: "imap.example.invalid", Port: 993}}},
	}, []policy.ServiceProbe{{
		ID: "ssh-gateway", Label: "SSH Gateway", Service: "overseas-default", Mode: "required", Kind: "ssh", Host: "ssh.example.invalid", Port: 22, TimeoutMS: 2000,
	}})
	if err := ValidatePackage(merged); err != nil {
		t.Fatalf("merged ssh package should validate cleanly: %v", err)
	}

	spec := ProbeSpec{
		ID: "ssh-check", Service: "overseas-default", Mode: "required", Kind: "ssh", TimeoutMS: 2000,
		SSHStep: &SSHStep{Host: sshHost, Port: sshPort},
	}
	res, err := (ProbeExecutor{}).Run(context.Background(), spec)
	if err != nil || res.State != Passed || res.Eligibility != "supported" || res.Reason != "ssh_banner_verified" {
		t.Fatalf("direct SSH probe failed: %+v err=%v", res, err)
	}

	// 2. Via HTTP CONNECT proxy (200 OK -> SSH banner, and 403 -> Denied ssh_port_blocked).
	var blockConnect atomic.Bool
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()
	go func() {
		for {
			clientConn, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				reqLine, err := br.ReadString('\n')
				if err != nil {
					return
				}
				var target string
				fmt.Sscanf(reqLine, "CONNECT %s ", &target)
				for {
					h, err := br.ReadString('\n')
					if err != nil || strings.TrimRight(h, "\r\n") == "" {
						break
					}
				}
				if blockConnect.Load() {
					_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
					return
				}
				up, err := net.DialTimeout("tcp", target, 2*time.Second)
				if err != nil {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer up.Close()
				_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); _, _ = io.Copy(up, br) }()
				go func() { defer wg.Done(); _, _ = io.Copy(c, up) }()
				wg.Wait()
			}(clientConn)
		}
	}()

	proxyExec := ProbeExecutor{ProxyURL: "http://netfleet:pass@" + proxyLn.Addr().String(), Timeout: 2 * time.Second}
	res, err = proxyExec.Run(context.Background(), spec)
	if err != nil || res.State != Passed || res.Reason != "ssh_banner_verified" {
		t.Fatalf("proxied SSH probe failed: %+v err=%v", res, err)
	}

	blockConnect.Store(true)
	res, err = proxyExec.Run(context.Background(), spec)
	if err != nil || res.State != Denied || res.Eligibility != "restricted" || res.Reason != "ssh_port_blocked" {
		t.Fatalf("403 blocked CONNECT should yield denied ssh_port_blocked, got %+v err=%v", res, err)
	}

	// 3. Non-SSH response yields Denied ssh_banner_invalid.
	httpHost, httpPort, stopHTTP := startSSHServer("http")
	defer stopHTTP()
	res, err = (ProbeExecutor{}).Run(context.Background(), ProbeSpec{
		ID: "ssh-bad-banner", Service: "overseas-default", Mode: "required", Kind: "ssh", TimeoutMS: 2000,
		SSHStep: &SSHStep{Host: httpHost, Port: httpPort},
	})
	if err != nil || res.State != Denied || res.Eligibility != "restricted" || res.Reason != "ssh_banner_invalid" {
		t.Fatalf("non-SSH response should yield denied ssh_banner_invalid, got %+v err=%v", res, err)
	}

	// 4. Immediate EOF yields Unknown.
	eofHost, eofPort, stopEOF := startSSHServer("eof")
	defer stopEOF()
	res, err = (ProbeExecutor{}).Run(context.Background(), ProbeSpec{
		ID: "ssh-eof", Service: "overseas-default", Mode: "required", Kind: "ssh", TimeoutMS: 2000,
		SSHStep: &SSHStep{Host: eofHost, Port: eofPort},
	})
	if err != nil || res.State != Unknown || res.Eligibility != "unknown" {
		t.Fatalf("EOF should yield unknown, got %+v err=%v", res, err)
	}
}

func TestBuildHTTPClientDisablesKeepAlivesForProxy(t *testing.T) {
	origTr := &http.Transport{}
	cliWithOrig := ProbeExecutor{
		Client:   &http.Client{Transport: origTr},
		ProxyURL: "http://127.0.0.1:18080",
	}.buildHTTPClient(true)

	tr, ok := cliWithOrig.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport, got %T", cliWithOrig.Transport)
	}
	if !tr.DisableKeepAlives {
		t.Fatalf("expected proxied Transport DisableKeepAlives=true")
	}
	if tr.Proxy == nil {
		t.Fatalf("expected proxied Transport Proxy to be configured")
	}
	if origTr.DisableKeepAlives || origTr.Proxy != nil {
		t.Fatalf("original Transport was mutated: DisableKeepAlives=%v proxySet=%v", origTr.DisableKeepAlives, origTr.Proxy != nil)
	}

	cliDefault := ProbeExecutor{ProxyURL: "http://127.0.0.1:18080"}.buildHTTPClient(true)
	trDefault, ok := cliDefault.Transport.(*http.Transport)
	if !ok || trDefault == nil || !trDefault.DisableKeepAlives {
		t.Fatalf("expected default-cloned proxied Transport DisableKeepAlives=true, got %#v", cliDefault.Transport)
	}
}

func TestGeminiRegionProbeRejectsGeoRedirectAndFakeKeyFalsePositive(t *testing.T) {
	pkg, err := LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	var gemSpec ProbeSpec
	for _, sp := range pkg.Probes {
		if sp.ID == "ai-gemini" {
			gemSpec = sp
			break
		}
	}
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0: // Supported region -> 301 to notebook.google.com
			w.Header().Set("Location", "https://notebook.google.com/")
			w.WriteHeader(http.StatusMovedPermanently)
		case 1: // HK / "送中" unsupported region -> 302 location=unsupported
			w.Header().Set("Location", "https://notebooklm.google?location=unsupported")
			w.WriteHeader(http.StatusFound)
		case 2: // Old false-positive payload (400 API_KEY_INVALID) must NOT pass
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"API_KEY_INVALID"}}`))
		case 3: // Risk-control redirect to sorry endpoint
			w.Header().Set("Location", "https://search.example.invalid/sorry/index?q=abc")
			w.WriteHeader(http.StatusFound)
		case 4: // HTTP 429 rate-limited egress IP
			w.WriteHeader(http.StatusTooManyRequests)
		case 5: // Inline 200 interstitial body
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html><body>Our systems have detected unusual traffic from your computer network.</body></html>`))
		}
	}))
	defer srv.Close()
	for i := range gemSpec.HTTPSteps {
		gemSpec.HTTPSteps[i].URL = srv.URL + "/"
	}
	exec := ProbeExecutor{
		ResolveIP: func(_ context.Context, _ string, family string) (string, error) {
			if family == "ipv4" {
				return "127.0.0.1", nil
			}
			return "", fmt.Errorf("no ipv6")
		},
	}

	res, err := exec.Run(context.Background(), gemSpec)
	if err != nil || res.State != Passed || res.Reason != "gemini_supported" {
		t.Fatalf("expected 301 -> notebook.google.com to pass, got %+v err=%v", res, err)
	}
	mode.Store(1)
	res, err = exec.Run(context.Background(), gemSpec)
	if err != nil || res.State != Denied || res.Reason != "gemini_location_restricted" {
		t.Fatalf("expected 302 location=unsupported to be denied, got %+v err=%v", res, err)
	}
	mode.Store(2)
	res, err = exec.Run(context.Background(), gemSpec)
	if err != nil || res.State == Passed {
		t.Fatalf("expected 400 API_KEY_INVALID not to falsely pass, got %+v err=%v", res, err)
	}
	for _, m := range []int32{3, 4, 5} {
		mode.Store(m)
		res, err = exec.Run(context.Background(), gemSpec)
		if err != nil || res.State != Denied || res.Reason != "gemini_risk_controlled" {
			t.Fatalf("mode %d: expected risk-control response to be denied as gemini_risk_controlled, got %+v err=%v", m, res, err)
		}
	}
}

func TestHTTPMultiSampleSplitExitDeniesAndBlipTolerates(t *testing.T) {
	var call atomic.Int32
	var scenario atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := call.Add(1)
		switch scenario.Load() {
		case 0: // 2 Passed + 1 Denied -> MUST immediately return Denied (zero tolerance for split NAT pool)
			if n == 2 {
				w.Header().Set("Location", "https://notebooklm.google?location=unsupported")
				w.WriteHeader(http.StatusFound)
				return
			}
			w.Header().Set("Location", "https://notebook.google.com/")
			w.WriteHeader(http.StatusMovedPermanently)
		case 1: // 3 Passed -> Passed
			w.Header().Set("Location", "https://notebook.google.com/")
			w.WriteHeader(http.StatusMovedPermanently)
		case 2: // 2 Passed + 1 Unknown (503) -> Passed (quorum 2/3, blip tolerant)
			if n == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Location", "https://notebook.google.com/")
			w.WriteHeader(http.StatusMovedPermanently)
		case 3: // 1 Passed + 2 Unknown -> Unknown
			if n == 1 {
				w.Header().Set("Location", "https://notebook.google.com/")
				w.WriteHeader(http.StatusMovedPermanently)
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	spec := ProbeSpec{
		ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http", TimeoutMS: 2000,
		HTTPSteps: []HTTPStep{{
			Name: "gemini-region", Method: "GET", URL: srv.URL + "/", Samples: 3,
			StepRules: []MatchRule{
				{Verdict: Denied, Reason: "gemini_location_restricted", StopOnMatch: true, StatusIn: []int{301, 302}, RedirectURLRegex: `location=unsupported`},
				{Verdict: Passed, Reason: "gemini_supported", StopOnMatch: true, StatusIn: []int{301, 302}, RedirectURLRegex: `notebook\.google\.com`},
			},
		}},
	}

	scenario.Store(0)
	call.Store(0)
	res, err := (ProbeExecutor{}).Run(context.Background(), spec)
	if err != nil || res.State != Denied || res.Reason != "gemini_location_restricted" {
		t.Fatalf("split exit (2 pass + 1 denied) must return Denied, got %+v err=%v", res, err)
	}

	scenario.Store(1)
	call.Store(0)
	res, err = (ProbeExecutor{}).Run(context.Background(), spec)
	if err != nil || res.State != Passed || res.Reason != "gemini_supported" {
		t.Fatalf("clean 3/3 pass must return Passed, got %+v err=%v", res, err)
	}

	scenario.Store(2)
	call.Store(0)
	res, err = (ProbeExecutor{}).Run(context.Background(), spec)
	if err != nil || res.State != Passed {
		t.Fatalf("2 pass + 1 transient unknown must tolerate blip and return Passed, got %+v err=%v", res, err)
	}

	scenario.Store(3)
	call.Store(0)
	res, err = (ProbeExecutor{}).Run(context.Background(), spec)
	if err != nil || res.State != Unknown {
		t.Fatalf("1 pass + 2 unknown must return Unknown, got %+v err=%v", res, err)
	}
}

func TestDeniedEscalatingCooldownAndInUsePassedTTL(t *testing.T) {
	tbl := NewHealthTable()
	now := time.Unix(1_700_000_000, 0)
	dp := DefaultDebouncePolicy()
	dp.Now = func() time.Time { return now }

	k := QualificationKey{PolicySHA: "p", ProviderDigest: "d", ServiceID: "gemini:ai-gemini", NodeUID: "jp8", ProbeVersion: "1.2.0"}

	// 1. InUsePassedTTL shortens Passed cache for active node (3m) while idle cache lasts 30m.
	tbl.PutQualification(k, QualificationResult{State: Passed, Reason: "ok", At: now})
	now = now.Add(3*time.Minute + time.Second)
	if _, ok := tbl.CachedQualification(k, true, dp); ok {
		t.Fatalf("expected active inUse Passed cache to expire after 3m InUsePassedTTL")
	}
	if _, ok := tbl.CachedQualification(k, false, dp); !ok {
		t.Fatalf("expected idle Passed cache to stay valid at 3m under 30m SelectionTTL")
	}

	// 2. Escalating Denied cooldown: 5m -> (intervening transient pass within 6h) -> 15m -> 45m -> 2h cap.
	now = now.Add(time.Minute)
	tbl.PutQualification(k, QualificationResult{State: Denied, Reason: "geo", At: now})
	if res, ok := tbl.GetQualification(k); !ok || res.DeniedStreak != 1 {
		t.Fatalf("expected DeniedStreak=1, got %+v", res)
	}
	now = now.Add(4 * time.Minute)
	if _, ok := tbl.CachedQualification(k, false, dp); !ok {
		t.Fatalf("expected streak=1 denied cached at 4m (<5m)")
	}
	now = now.Add(61 * time.Second)
	if _, ok := tbl.CachedQualification(k, false, dp); ok {
		t.Fatalf("expected streak=1 denied expired after 5m")
	}

	// Flapping node passes once transiently, then denies again within 6h -> must escalate to streak=2 (15m).
	tbl.PutQualification(k, QualificationResult{State: Passed, Reason: "blip_pass", At: now})
	now = now.Add(3 * time.Minute)
	tbl.PutQualification(k, QualificationResult{State: Denied, Reason: "geo", At: now})
	if res, ok := tbl.GetQualification(k); !ok || res.DeniedStreak != 2 {
		t.Fatalf("expected DeniedStreak=2 after flapping, got %+v", res)
	}
	now = now.Add(14 * time.Minute)
	if _, ok := tbl.CachedQualification(k, false, dp); !ok {
		t.Fatalf("expected streak=2 denied still cached at 14m (<15m)")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := tbl.CachedQualification(k, false, dp); ok {
		t.Fatalf("expected streak=2 denied expired at 16m (>15m)")
	}

	// Streak=3 -> 45m; Streak=4 -> 2h cap.
	tbl.PutQualification(k, QualificationResult{State: Denied, Reason: "geo", At: now})
	now = now.Add(44 * time.Minute)
	if _, ok := tbl.CachedQualification(k, false, dp); !ok {
		t.Fatalf("expected streak=3 denied still cached at 44m (<45m)")
	}
	now = now.Add(2 * time.Minute)
	tbl.PutQualification(k, QualificationResult{State: Denied, Reason: "geo", At: now})
	if res, ok := tbl.GetQualification(k); !ok || res.DeniedStreak != 4 {
		t.Fatalf("expected DeniedStreak=4, got %+v", res)
	}
	now = now.Add(119 * time.Minute)
	if _, ok := tbl.CachedQualification(k, false, dp); !ok {
		t.Fatalf("expected streak=4 denied still cached at 119m (<2h cap)")
	}

	// 3. After >=6h clean window, DeniedStreak decays back to 1 (5m).
	now = now.Add(6*time.Hour + time.Minute)
	tbl.PutQualification(k, QualificationResult{State: Denied, Reason: "geo", At: now})
	if res, ok := tbl.GetQualification(k); !ok || res.DeniedStreak != 1 {
		t.Fatalf("expected DeniedStreak decayed back to 1 after >6h, got %+v", res)
	}
}

func loadBuiltinGeminiSpec(t *testing.T) ProbeSpec {
	t.Helper()
	pkg, err := LoadDefaultPackage()
	if err != nil {
		t.Fatal(err)
	}
	for _, sp := range pkg.Probes {
		if sp.ID == "ai-gemini" {
			return sp
		}
	}
	t.Fatal("missing built-in ai-gemini probe")
	return ProbeSpec{}
}

func TestGeminiProbeRejectsDomainOnlyWARPFakeUnlock(t *testing.T) {
	spec := loadBuiltinGeminiSpec(t)
	if len(spec.HTTPSteps) != 3 {
		t.Fatalf("expected 3 ai-gemini steps, got %d", len(spec.HTTPSteps))
	}
	// Step 1 (domain) gets WARP spoofed 301; Step 2 (ipv4_literal) exposes native 302 location=unsupported.
	domSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://notebook.google.com/")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer domSrv.Close()
	v4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://notebooklm.google?location=unsupported")
		w.WriteHeader(http.StatusFound)
	}))
	defer v4Srv.Close()

	spec.HTTPSteps[0].URL = domSrv.URL + "/"
	spec.HTTPSteps[1].URL = v4Srv.URL + "/"
	spec.HTTPSteps[2].URL = v4Srv.URL + "/"
	exec := ProbeExecutor{
		ResolveIP: func(_ context.Context, _ string, family string) (string, error) {
			if family == "ipv4" {
				return "127.0.0.1", nil
			}
			return "::1", nil
		},
	}
	res, err := exec.Run(context.Background(), spec)
	if err != nil || res.State != Denied || res.Reason != "gemini_native_ip_restricted" {
		t.Fatalf("expected domain-only fake unlock to fail with gemini_native_ip_restricted, got %+v err=%v", res, err)
	}
}

func TestGeminiProbeRejectsSplitStackRestrictedIPv6(t *testing.T) {
	spec := loadBuiltinGeminiSpec(t)
	passSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://notebook.google.com/")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer passSrv.Close()
	v6Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://notebooklm.google?location=unsupported")
		w.WriteHeader(http.StatusFound)
	}))
	defer v6Srv.Close()

	spec.HTTPSteps[0].URL = passSrv.URL + "/"
	spec.HTTPSteps[1].URL = passSrv.URL + "/"
	spec.HTTPSteps[2].URL = v6Srv.URL + "/"
	exec := ProbeExecutor{
		ResolveIP: func(_ context.Context, _ string, family string) (string, error) {
			if family == "ipv4" {
				return "127.0.0.1", nil
			}
			// Bind to v6Srv loopback IPv4 via ResolveIP override in unit test so both stacks are exercised cleanly.
			return "127.0.0.1", nil
		},
	}
	res, err := exec.Run(context.Background(), spec)
	if err != nil || res.State != Denied || res.Reason != "gemini_native_ip_restricted" {
		t.Fatalf("expected restricted ipv6 split-stack node to fail with gemini_native_ip_restricted, got %+v err=%v", res, err)
	}
}

func TestGeminiProbePassesIPv4OnlyProxyIgnoringIPv6TransportError(t *testing.T) {
	spec := loadBuiltinGeminiSpec(t)
	passSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://notebook.google.com/")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer passSrv.Close()

	for i := range spec.HTTPSteps {
		spec.HTTPSteps[i].URL = passSrv.URL + "/"
	}
	exec := ProbeExecutor{
		ResolveIP: func(_ context.Context, _ string, family string) (string, error) {
			if family == "ipv4" {
				return "127.0.0.1", nil
			}
			return "", fmt.Errorf("ipv6 unreachable on ipv4-only proxy")
		},
	}
	res, err := exec.Run(context.Background(), spec)
	if err != nil || res.State != Passed || res.Reason != "gemini_supported" {
		t.Fatalf("expected IPv4-only clean proxy to pass when IPv6 returns transport error, got %+v err=%v", res, err)
	}
}

func TestGeminiProbeMultiStepDoesNotFallThroughOnInconclusiveStep1(t *testing.T) {
	spec := loadBuiltinGeminiSpec(t)
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer errSrv.Close()
	passSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://notebook.google.com/")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer passSrv.Close()

	spec.HTTPSteps[0].URL = errSrv.URL + "/"
	spec.HTTPSteps[1].URL = passSrv.URL + "/"
	spec.HTTPSteps[2].URL = passSrv.URL + "/"
	exec := ProbeExecutor{
		ResolveIP: func(_ context.Context, _ string, _ string) (string, error) {
			return "127.0.0.1", nil
		},
	}
	res, err := exec.Run(context.Background(), spec)
	if err != nil || res.State != Unknown {
		t.Fatalf("expected inconclusive step 1 (HTTP 503) to fail closed to Unknown without falling through, got %+v err=%v", res, err)
	}
}

func TestLiteralDialModeSendsIPConnectWithDomainSNI(t *testing.T) {
	var seenSNI, seenHost atomic.Value
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			seenSNI.Store(r.TLS.ServerName)
		}
		seenHost.Store(r.Host)
		w.Header().Set("Location", "https://notebook.google.com/")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer tlsSrv.Close()

	srvURL, err := url.Parse(tlsSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, _ := net.SplitHostPort(srvURL.Host)

	var connectTarget atomic.Value
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()
	go func() {
		for {
			c, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				reqLine, err := br.ReadString('\n')
				if err != nil {
					return
				}
				var target string
				fmt.Sscanf(reqLine, "CONNECT %s ", &target)
				connectTarget.Store(target)
				for {
					h, err := br.ReadString('\n')
					if err != nil || strings.TrimRight(h, "\r\n") == "" {
						break
					}
				}
				up, err := net.DialTimeout("tcp", target, 2*time.Second)
				if err != nil {
					_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer up.Close()
				_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); _, _ = io.Copy(up, br) }()
				go func() { defer wg.Done(); _, _ = io.Copy(conn, up) }()
				wg.Wait()
			}(c)
		}
	}()

	spec := ProbeSpec{
		ID: "ai-gemini", Service: "gemini", Mode: "required", Kind: "http", TimeoutMS: 2000,
		HTTPSteps: []HTTPStep{{
			Name:     "gemini-native-ipv4",
			Method:   "GET",
			URL:      "https://example.com:" + portStr + "/",
			DialMode: "ipv4_literal",
			StepRules: []MatchRule{
				{Verdict: Passed, Reason: "gemini_supported", StopOnMatch: true, StatusIn: []int{301}, RedirectURLRegex: `notebook\.google\.com`},
			},
		}},
	}
	exec := ProbeExecutor{
		Client:   tlsSrv.Client(),
		ProxyURL: "http://" + proxyLn.Addr().String(),
		Timeout:  2 * time.Second,
		ResolveIP: func(_ context.Context, host, family string) (string, error) {
			if host != "example.com" || family != "ipv4" {
				return "", fmt.Errorf("unexpected resolve(%s, %s)", host, family)
			}
			return "127.0.0.1", nil
		},
	}
	res, err := exec.Run(context.Background(), spec)
	if err != nil || res.State != Passed || res.Reason != "gemini_supported" {
		t.Fatalf("literal TLS probe via CONNECT failed: %+v err=%v", res, err)
	}
	wantTarget := net.JoinHostPort("127.0.0.1", portStr)
	if got, _ := connectTarget.Load().(string); got != wantTarget {
		t.Fatalf("expected proxy CONNECT target %q, got %q", wantTarget, got)
	}
	if got, _ := seenSNI.Load().(string); got != "example.com" {
		t.Fatalf("expected TLS SNI example.com, got %q", got)
	}
	if got, _ := seenHost.Load().(string); got != "example.com:"+portStr {
		t.Fatalf("expected HTTP Host example.com:%s, got %q", portStr, got)
	}
}

func TestIsValidPublicLiteralIPRejectsFakeIPAndPrivate(t *testing.T) {
	for _, tc := range []struct {
		ip     string
		family string
		want   bool
	}{
		{"198.18.0.1", "ipv4", false},
		{"198.19.255.254", "ipv4", false},
		{"127.0.0.1", "ipv4", false},
		{"10.0.0.1", "ipv4", false},
		{"172.16.0.1", "ipv4", false},
		{"172.31.255.1", "ipv4", false},
		{"169.254.1.1", "ipv4", false},
		{"0.0.0.0", "ipv4", false},
		{"74.125.130.101", "ipv4", true},
		{"74.125.130.101", "ipv6", false},
		{"::1", "ipv6", false},
		{"fc00::1", "ipv6", false},
		{"fe80::1", "ipv6", false},
		{"2404:6800:4003:c01::64", "ipv6", true},
		{"2404:6800:4003:c01::64", "ipv4", false},
	} {
		parsed := net.ParseIP(tc.ip)
		if got := isValidPublicLiteralIP(parsed, tc.family); got != tc.want {
			t.Fatalf("isValidPublicLiteralIP(%s, %s) = %v, want %v", tc.ip, tc.family, got, tc.want)
		}
	}
}

func TestRunActiveLayer1ConfirmationProbe(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decoded, _ := url.PathUnescape(r.URL.Path)
		key := ""
		switch {
		case strings.Contains(decoded, "healthy"):
			key = "healthy"
		case strings.Contains(decoded, "flapping"):
			key = "flapping"
		case strings.Contains(decoded, "recovering"):
			key = "recovering"
		case strings.Contains(decoded, "histfail"):
			key = "histfail"
		}
		mu.Lock()
		calls[key]++
		n := calls[key]
		mu.Unlock()
		switch key {
		case "flapping", "histfail":
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]int{"delay": 9})
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "error"})
			return
		default:
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 25})
		}
	}))
	defer srv.Close()

	now := time.Unix(1_700_000_000, 0)
	tbl := NewHealthTable()
	tbl.ObserveFailure("u-histfail", now) // fail_eff = 0.20 >= 0.15

	nodes := []Node{
		{ProviderID: "p1", Name: "healthy", UID: "u-healthy", RegionID: "hk", Role: "primary", InUse: true},
		{ProviderID: "p1", Name: "flapping", UID: "u-flapping", RegionID: "hk", Role: "primary", InUse: true},
		{ProviderID: "p1", Name: "recovering", UID: "u-recovering", RegionID: "hk", Role: "primary", InUse: true},
		{ProviderID: "p1", Name: "histfail", UID: "u-histfail", RegionID: "hk", Role: "primary", InUse: true},
	}
	suspicious := map[string]bool{
		"u-flapping":   true,
		"u-recovering": true,
	}
	states := map[string]SampleState{}
	err := RunActiveLayer1(context.Background(), srv.Client(), srv.URL, nodes, Layer1Config{
		GlobalConcurrency: 4, PerProviderConcurrency: 4, Timeout: 2 * time.Second, Now: func() time.Time { return now },
	}, tbl, suspicious, func(s Sample) {
		states[s.Node.UID] = s.State
	})
	if err != nil {
		t.Fatalf("RunActiveLayer1 failed: %v", err)
	}
	if calls["healthy"] != 1 || states["u-healthy"] != Available {
		t.Fatalf("healthy node should run 1 probe and pass: calls=%d state=%v", calls["healthy"], states["u-healthy"])
	}
	if calls["flapping"] != 2 || states["u-flapping"] != Failed {
		t.Fatalf("suspicious flapping node should fail confirmation probe 2: calls=%d state=%v", calls["flapping"], states["u-flapping"])
	}
	if calls["histfail"] != 2 || states["u-histfail"] != Failed {
		t.Fatalf("histfail node (EffectiveFail>=0.15) should fail confirmation probe 2: calls=%d state=%v", calls["histfail"], states["u-histfail"])
	}
	if calls["recovering"] != 2 || states["u-recovering"] != Available {
		t.Fatalf("suspicious recovering node passing both probes should pass: calls=%d state=%v", calls["recovering"], states["u-recovering"])
	}
}

func TestRunTLSSamplesAndPortBlocked(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "smtp.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"smtp.test"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}}

	// 1. Samples=2 succeeds only when both independent connections finish TLS handshake.
	lnOK, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lnOK.Close()
	var okConns atomic.Int32
	go func() {
		for {
			c, err := lnOK.Accept()
			if err != nil {
				return
			}
			okConns.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				tc := tls.Server(conn, tlsCfg)
				_ = tc.Handshake()
			}(c)
		}
	}()
	hostOK, portOKStr, _ := net.SplitHostPort(lnOK.Addr().String())
	var portOK int
	_, _ = fmt.Sscanf(portOKStr, "%d", &portOK)
	specOK := ProbeSpec{
		ID: "tls-ok", Service: "gmail", Mode: "required", Kind: "tls", TimeoutMS: 2000,
		TLSStep:      &TLSStep{Host: hostOK, Port: portOK, VerifyCert: false, Samples: 2},
		VerdictRules: VerdictRules{DefaultReason: "tls_verified"},
	}
	execOK := ProbeExecutor{Timeout: 2 * time.Second}
	resOK, err := execOK.Run(context.Background(), specOK)
	if err != nil || resOK.State != Passed || resOK.Reason != "tls_verified" {
		t.Fatalf("expected Passed tls_verified, got res=%+v err=%v", resOK, err)
	}
	if okConns.Load() != 2 {
		t.Fatalf("expected 2 independent TLS connections, got %d", okConns.Load())
	}

	// 2. Rate-limited exit: sample 1 succeeds, sample 2 stalls/closes -> Unknown with sample_2 prefix.
	lnFlaky, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lnFlaky.Close()
	var flakyConns atomic.Int32
	go func() {
		for {
			c, err := lnFlaky.Accept()
			if err != nil {
				return
			}
			n := flakyConns.Add(1)
			go func(conn net.Conn, idx int32) {
				defer conn.Close()
				if idx == 1 {
					tc := tls.Server(conn, tlsCfg)
					_ = tc.Handshake()
					return
				}
				time.Sleep(150 * time.Millisecond)
			}(c, n)
		}
	}()
	hostFlaky, portFlakyStr, _ := net.SplitHostPort(lnFlaky.Addr().String())
	var portFlaky int
	_, _ = fmt.Sscanf(portFlakyStr, "%d", &portFlaky)
	specFlaky := ProbeSpec{
		ID: "tls-flaky", Service: "gmail", Mode: "required", Kind: "tls", TimeoutMS: 250,
		TLSStep: &TLSStep{Host: hostFlaky, Port: portFlaky, VerifyCert: false, Samples: 2},
	}
	resFlaky, err := (ProbeExecutor{Timeout: 250 * time.Millisecond}).Run(context.Background(), specFlaky)
	if err != nil || resFlaky.State != Unknown || !strings.HasPrefix(resFlaky.Reason, "sample_2:") {
		t.Fatalf("expected Unknown with sample_2: prefix, got res=%+v err=%v", resFlaky, err)
	}

	// 3. Proxy CONNECT 403 -> Denied tls_port_blocked.
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()
	go func() {
		for {
			c, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				for {
					line, err := br.ReadString('\n')
					if err != nil || line == "\r\n" {
						break
					}
				}
				_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
			}(c)
		}
	}()
	resBlocked, err := (ProbeExecutor{
		Timeout:  2 * time.Second,
		ProxyURL: "http://" + proxyLn.Addr().String(),
	}).Run(context.Background(), ProbeSpec{
		ID: "tls-blocked", Service: "gmail", Mode: "required", Kind: "tls", TimeoutMS: 2000,
		TLSStep: &TLSStep{Host: "smtp.gmail.com", Port: 465, VerifyCert: true, Samples: 2},
	})
	if err != nil || resBlocked.State != Denied || resBlocked.Eligibility != "restricted" || resBlocked.Reason != "tls_port_blocked" {
		t.Fatalf("expected Denied tls_port_blocked, got res=%+v err=%v", resBlocked, err)
	}
}
