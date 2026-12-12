package prober

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestSE014RunTLSBoundsHandshakeAgainstBlackholedPeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	hold := make(chan struct{})
	defer close(hold)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				<-hold
			}(conn)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	exec := ProbeExecutor{Timeout: 80 * time.Millisecond}
	start := time.Now()
	res, err := exec.Run(context.Background(), ProbeSpec{
		ID:        "tls-blackhole",
		Kind:      "tls",
		TimeoutMS: 80,
		TLSStep: &TLSStep{
			Host:       host,
			Port:       port,
			VerifyCert: false,
		},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if res.State != Unknown {
		t.Fatalf("expected Unknown verdict on TLS handshake timeout, got %+v", res)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("expected bounded TLS handshake timeout (~80ms), took %v", elapsed)
	}
}

func TestSE014Layer1KeepAliveAndProxyPoolingAndGenerationPruning(t *testing.T) {
	var newConns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"delay":12}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	nodes := []Node{
		{UID: "n1", ProviderID: "p1", Name: "node-1", Role: "primary", RegionID: "hk"},
		{UID: "n2", ProviderID: "p1", Name: "node-2", Role: "primary", RegionID: "hk"},
		{UID: "n3", ProviderID: "p1", Name: "node-3", Role: "primary", RegionID: "hk"},
		{UID: "n4", ProviderID: "p1", Name: "node-4", Role: "primary", RegionID: "hk"},
	}
	table := NewHealthTable()
	err := RunLayer1(context.Background(), nil, srv.URL, nodes, Layer1Config{
		GlobalConcurrency:      1,
		PerProviderConcurrency: 1,
		Timeout:                2 * time.Second,
	}, table, nil)
	if err != nil {
		t.Fatalf("RunLayer1: %v", err)
	}
	if got := newConns.Load(); got != 1 {
		t.Fatalf("expected loopback keep-alive reuse (1 TCP connection across 4 serial probes), got %d", got)
	}

	pu, _ := url.Parse("http://localhost:17890")
	tr1 := sharedProxyTransport("http://localhost:17890", pu)
	tr2 := sharedProxyTransport("http://localhost:17890", pu)
	if tr1 != tr2 || !tr1.DisableKeepAlives {
		t.Fatalf("expected pooled proxy transport instance with DisableKeepAlives=true")
	}

	for gen := 0; gen < 20; gen++ {
		table.PutQualification(QualificationKey{
			PolicySHA:      fmt.Sprintf("policy-%d", gen),
			ProviderDigest: fmt.Sprintf("digest-%d", gen),
			ServiceID:      "openai",
			NodeUID:        "n1",
			ProbeVersion:   "v1",
		}, QualificationResult{State: Passed})
	}
	if got := table.QualificationLen(); got != 1 {
		t.Fatalf("expected superseded generations for (openai, n1, v1) to stay bounded at 1, got %d", got)
	}
	table.PutQualification(QualificationKey{
		PolicySHA:      "policy-old",
		ProviderDigest: "digest-old",
		ServiceID:      "anthropic",
		NodeUID:        "retired-node",
		ProbeVersion:   "v1",
	}, QualificationResult{State: Passed})
	pruned := table.PruneQualificationGenerations("policy-19", map[string]bool{"digest-19": true})
	if pruned != 1 || table.QualificationLen() != 1 {
		t.Fatalf("expected PruneQualificationGenerations to evict 1 retired entry, pruned=%d len=%d", pruned, table.QualificationLen())
	}
}
