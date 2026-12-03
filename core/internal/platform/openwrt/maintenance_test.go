package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestActiveTailscaleInterfaces(t *testing.T) {
	linkOutput := strings.Join([]string{
		`1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000\    link/loopback 00:00:00:00:00:00 brd 00:00:00:00:00:00`,
		`2: eth0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc fq_codel master br-lan state UP mode DEFAULT group default qlen 1000\    link/ether bc:24:11:b4:34:fd brd ff:ff:ff:ff:ff:ff`,
		`7: tailscale1@NONE: <POINTOPOINT,MULTICAST,NOARP> mtu 1280 qdisc noop state DOWN mode DEFAULT group default qlen 500\    link/none`,
		`8: tailscale0: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1280 qdisc fq_codel state UNKNOWN mode DEFAULT group default qlen 500\    link/none`,
		`9: tailscale2: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1280 qdisc fq_codel state UNKNOWN mode DEFAULT group default qlen 500\    link/none`,
		`10: tailscale0: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1280 qdisc fq_codel state UNKNOWN mode DEFAULT group default qlen 500\    link/none`,
	}, "\n")

	got := activeTailscaleInterfaces(linkOutput)
	want := []string{"tailscale0", "tailscale2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("activeTailscaleInterfaces() = %#v, want %#v", got, want)
	}
}

func TestFW4ChainAllowsInterface(t *testing.T) {
	cases := []struct {
		name  string
		chain string
		want  bool
	}{
		{
			name: "default fw4 input without tailscale",
			chain: `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy drop;
		iif "lo" accept
		iifname "br-lan" jump input_lan
		iifname "eth1" jump input_wan
		jump handle_reject
	}
}`,
			want: false,
		},
		{
			name: "dedicated tailscale zone",
			chain: `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy drop;
		iifname "br-lan" jump input_lan
		iifname "tailscale0" jump input_tailscale
		jump handle_reject
	}
}`,
			want: true,
		},
		{
			name: "tailscale0 grouped into lan set",
			chain: `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy drop;
		iifname { "br-lan", "tailscale0" } jump input_lan
		jump handle_reject
	}
}`,
			want: true,
		},
		{
			name: "interface wildcard tailscale0*",
			chain: `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy drop;
		iifname "tailscale0*" accept
	}
}`,
			want: true,
		},
		{
			name: "family wildcard tailscale*",
			chain: `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy drop;
		iifname "tailscale*" accept
	}
}`,
			want: true,
		},
		{
			name: "permissive policy accept without deny directive",
			chain: `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy accept;
		iif "lo" accept
	}
}`,
			want: true,
		},
		{
			name: "policy accept with explicit handle_reject",
			chain: `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy accept;
		iifname "br-lan" jump input_lan
		jump handle_reject
	}
}`,
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fw4ChainAllowsInterface(tc.chain, "tailscale0"); got != tc.want {
				t.Fatalf("fw4ChainAllowsInterface() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDiagnosticsGetSystemWarnings(t *testing.T) {
	const (
		linkWithoutTailscale = `1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 state UNKNOWN\    link/loopback
2: br-lan: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 state UP\    link/ether bc:24:11:b4:34:fd`
		linkWithTailscale = linkWithoutTailscale + "\n" + `8: tailscale0: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1280 state UNKNOWN\    link/none`
		fw4InputMissing   = `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy drop;
		iif "lo" accept
		iifname "br-lan" jump input_lan
		jump handle_reject
	}
}`
		fw4InputAllowed = `table inet fw4 {
	chain input {
		type filter hook input priority filter; policy drop;
		iif "lo" accept
		iifname "br-lan" jump input_lan
		iifname "tailscale0" jump input_tailscale
		jump handle_reject
	}
}`
		fw4ForwardMissing = `table inet fw4 {
	chain forward {
		type filter hook forward priority filter; policy drop;
		iifname "br-lan" jump forward_lan
		jump handle_reject
	}
}`
		fw4ForwardAllowed = `table inet fw4 {
	chain forward {
		type filter hook forward priority filter; policy drop;
		iifname "br-lan" jump forward_lan
		iifname "tailscale0" jump forward_tailscale
		jump handle_reject
	}
}`
	)

	newTestDaemon := func(t *testing.T, fn func(name string, args ...string) ([]byte, error)) *Daemon {
		t.Helper()
		tmp := t.TempDir()
		cfg := DefaultGatewayConfig()
		cfg.StateRoot = tmp
		cfg.NativeRoot = filepath.Join(tmp, "native")
		cfg.RunDir = filepath.Join(tmp, "native", "run")
		cfg.StateDir = filepath.Join(tmp, "native", "state")
		cfg.BackendFile = filepath.Join(tmp, "backend.json")
		cfg.CgroupRoot = filepath.Join(tmp, "cgroup")
		cfg.ProcRoot = filepath.Join(tmp, "proc")
		cfg.Runner = &fakeRunner{fn: fn}
		d, err := NewDaemon(DaemonOptions{
			StateDir:   tmp,
			SocketPath: filepath.Join(t.TempDir(), "netfleetd.sock"),
			GatewayCfg: &cfg,
		})
		if err != nil {
			t.Fatalf("NewDaemon(): %v", err)
		}
		t.Cleanup(func() { d.rec.Close() })
		return d
	}

	t.Run("no tailscale interface returns empty JSON array", func(t *testing.T) {
		d := newTestDaemon(t, func(name string, args ...string) ([]byte, error) {
			if name == "ip" && strings.Join(args, " ") == "-o link show" {
				return []byte(linkWithoutTailscale), nil
			}
			return nil, nil
		})
		res := d.diagnosticsGet(context.Background())
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("json.Marshal(diagnosticsGet): %v", err)
		}
		if !strings.Contains(string(raw), `"warnings":[]`) {
			t.Fatalf("expected warnings as empty JSON array, got: %s", string(raw))
		}
	})

	t.Run("missing input and forward emits combined warning", func(t *testing.T) {
		d := newTestDaemon(t, func(name string, args ...string) ([]byte, error) {
			cmd := name + " " + strings.Join(args, " ")
			switch cmd {
			case "ip -o link show":
				return []byte(linkWithTailscale), nil
			case "nft list chain inet fw4 input":
				return []byte(fw4InputMissing), nil
			case "nft list chain inet fw4 forward":
				return []byte(fw4ForwardMissing), nil
			default:
				return nil, nil
			}
		})
		warnings := d.diagnosticsGet(context.Background())["warnings"].([]DiagnosticWarning)
		if len(warnings) != 1 {
			t.Fatalf("len(warnings) = %d, want 1", len(warnings))
		}
		if warnings[0].Code != "tailscale_fw4_zone_missing" || warnings[0].Severity != "warning" {
			t.Fatalf("unexpected warning metadata: %+v", warnings[0])
		}
		if !strings.Contains(warnings[0].Detail, "input 与 forward") {
			t.Fatalf("expected input and forward detail, got: %s", warnings[0].Detail)
		}
	})

	t.Run("missing input only emits input-only warning", func(t *testing.T) {
		d := newTestDaemon(t, func(name string, args ...string) ([]byte, error) {
			cmd := name + " " + strings.Join(args, " ")
			switch cmd {
			case "ip -o link show":
				return []byte(linkWithTailscale), nil
			case "nft list chain inet fw4 input":
				return []byte(fw4InputMissing), nil
			case "nft list chain inet fw4 forward":
				return []byte(fw4ForwardAllowed), nil
			default:
				return nil, nil
			}
		})
		warnings := d.diagnosticsGet(context.Background())["warnings"].([]DiagnosticWarning)
		if len(warnings) != 1 {
			t.Fatalf("len(warnings) = %d, want 1", len(warnings))
		}
		if !strings.Contains(warnings[0].Detail, "input 链") || strings.Contains(warnings[0].Detail, "input 与 forward") {
			t.Fatalf("expected input-only detail, got: %s", warnings[0].Detail)
		}
	})

	t.Run("allowed in fw4 input returns no warning", func(t *testing.T) {
		d := newTestDaemon(t, func(name string, args ...string) ([]byte, error) {
			cmd := name + " " + strings.Join(args, " ")
			switch cmd {
			case "ip -o link show":
				return []byte(linkWithTailscale), nil
			case "nft list chain inet fw4 input":
				return []byte(fw4InputAllowed), nil
			default:
				return nil, nil
			}
		})
		warnings := d.diagnosticsGet(context.Background())["warnings"].([]DiagnosticWarning)
		if len(warnings) != 0 {
			t.Fatalf("expected 0 warnings, got: %+v", warnings)
		}
	})

	t.Run("non-fw4 system fails open silently", func(t *testing.T) {
		d := newTestDaemon(t, func(name string, args ...string) ([]byte, error) {
			cmd := name + " " + strings.Join(args, " ")
			switch cmd {
			case "ip -o link show":
				return []byte(linkWithTailscale), nil
			case "nft list chain inet fw4 input":
				return nil, errors.New("No such file or directory")
			default:
				return nil, nil
			}
		})
		warnings := d.diagnosticsGet(context.Background())["warnings"].([]DiagnosticWarning)
		if len(warnings) != 0 {
			t.Fatalf("expected fail-open with 0 warnings, got: %+v", warnings)
		}
	})
}
