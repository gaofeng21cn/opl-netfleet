package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/platform/macos"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/platform/openwrt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/subscriptions"
)

var version = "0.1.0-netfleetd"

func main() {
	if os.Getenv("GOMEMLIMIT") == "" {
		// Guard router RSS by defaulting to a 32 MiB soft heap limit when unset.
		debug.SetMemoryLimit(32 << 20)
	}
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "desktop" {
		if err := runDesktop(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "daemon" {
		if err := runOpenWrtDaemon(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "rpcd" {
		if err := runOpenWrtRPCD(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "action" {
		if err := runOpenWrtAction(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "gateway" {
		if err := runOpenWrtGateway(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "upgrade" {
		if err := runOpenWrtUpgrade(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "cloud" {
		if err := runOpenWrtCloud(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "check" {
		if err := runCheck(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	fs := flag.NewFlagSet("netfleetd", flag.ExitOnError)
	socket := fs.String("socket", "/tmp/netfleetd.sock", "Unix socket path")
	httpAddr := fs.String("http", "", "optional loopback HTTP address")
	stateDir := fs.String("state-dir", "/var/lib/opl-netfleet", "state directory")
	mihomoBin := fs.String("mihomo-bin", "mihomo", "Mihomo executable")
	mihomoAPI := fs.String("mihomo-api", "", "Mihomo controller base URL")
	mihomoSecret := fs.String("mihomo-secret", "", "Mihomo controller bearer secret")
	probesFile := fs.String("probes-file", "", "probe package path")
	bundleFile := fs.String("bundle-file", "", "base-v2 bundle path")
	token := fs.String("token", "", "loopback bearer token")
	_ = mihomoBin
	_ = fs.Parse(os.Args[1:])
	if err := runDaemon(*socket, *httpAddr, *stateDir, *mihomoAPI, *mihomoSecret, *probesFile, *bundleFile, *token); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runDaemon(socket, httpAddr, stateDir, mihomoAPI, mihomoSecret, probesFile, bundleFile, token string) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	subs := subscriptions.NewManager(filepath.Join(stateDir, "subscriptions"))
	_ = subs.Load()

	var mclient *reconciler.MihomoClient
	if mihomoAPI != "" {
		mclient = &reconciler.MihomoClient{BaseURL: mihomoAPI, Secret: mihomoSecret}
	}
	rec := reconciler.New(reconciler.NoopPlatform{}, mclient, filepath.Join(stateDir, "recovery.json"))
	defer rec.Close()

	var bundlePtr *policy.BaseBundle
	if bundleFile != "" {
		b, err := policy.LoadBaseV2(bundleFile)
		if err != nil {
			return err
		}
		bundlePtr = &b
	}

	var probesPtr *prober.ProbePackage
	if probesFile != "" {
		raw, err := os.ReadFile(probesFile)
		if err != nil {
			return err
		}
		pkg, err := prober.LoadPackage(raw)
		if err != nil {
			return err
		}
		probesPtr = &pkg
	} else if pkg, err := prober.LoadDefaultPackage(); err == nil {
		probesPtr = &pkg
	}

	srv, err := api.NewServer(api.Options{
		StateDir:      stateDir,
		BearerToken:   token,
		Reconciler:    rec,
		Subscriptions: subs,
		BaseBundle:    bundlePtr,
		Probes:        probesPtr,
		Mihomo:        mclient,
		Version:       version,
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := srv.ListenUnix(ctx, socket)
	if err != nil {
		return err
	}
	defer ln.Close()
	if httpAddr != "" {
		if _, err := srv.ListenHTTP(ctx, httpAddr); err != nil {
			return err
		}
	}
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Close(shutdown)
}

func runCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	policyPath := fs.String("policy", "", "policy JSON")
	basePath := fs.String("bundle", "", "base-v2 JSON")
	probesPath := fs.String("probes", "", "probes.v1 JSON")
	mihomoBin := fs.String("mihomo-bin", "mihomo", "Mihomo executable")
	configPath := fs.String("config", "", "compiled Mihomo config")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *policyPath != "" {
		p, err := policy.Load(*policyPath)
		if err != nil {
			return err
		}
		if *basePath != "" {
			b, err := policy.LoadBaseV2(*basePath)
			if err != nil {
				return err
			}
			if err = p.ValidateWithServices(b.Services); err != nil {
				return err
			}
		} else if err := p.Validate(); err != nil {
			return err
		}
		r, _ := p.Revision()
		fmt.Printf("policy revision %s\n", r)
	}
	if *probesPath != "" {
		b, err := os.ReadFile(*probesPath)
		if err != nil {
			return err
		}
		if _, err = prober.LoadPackage(b); err != nil {
			return err
		}
		fmt.Println("probes valid")
	}
	if *configPath != "" {
		if err := reconciler.ValidateWithMihomo(context.Background(), *mihomoBin, *configPath); err != nil {
			return err
		}
		fmt.Println("mihomo config valid")
	}
	return nil
}

func writeJSON(v any) { _ = json.NewEncoder(os.Stdout).Encode(v) }

func runDesktop(args []string) error {
	fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
	stateDir := fs.String("state", "", "macOS desktop state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		home, _ := os.UserHomeDir()
		*stateDir = filepath.Join(home, "Library", "Application Support", "OPL NetFleet")
	}
	ppid := 0
	if raw := os.Getenv("NETFLEET_PARENT_PID"); raw != "" {
		ppid, _ = strconv.Atoi(raw)
	}
	runtimeRoot := os.Getenv("NETFLEET_RUNTIME_ROOT")
	appRoot := os.Getenv("NETFLEET_APP_ROOT")
	webRoot := os.Getenv("NETFLEET_WEB_ROOT")
	if webRoot == "" && appRoot != "" {
		webRoot = filepath.Join(appRoot, "desktop", "web")
	}
	builtinRoot := os.Getenv("NETFLEET_BUILTIN_ROOT")
	if builtinRoot == "" && appRoot != "" {
		builtinRoot = filepath.Join(appRoot, "builtin")
	}
	dashRoot := os.Getenv("NETFLEET_DASHBOARD_ROOT")
	if dashRoot == "" && appRoot != "" {
		dashRoot = filepath.Join(appRoot, "dashboard")
	}
	installScript := os.Getenv("NETFLEET_HELPER_INSTALL_SCRIPT")
	if installScript == "" && appRoot != "" {
		installScript = filepath.Join(appRoot, "desktop", "helper", "install.sh")
	}
	brandLogo := os.Getenv("NETFLEET_BRAND_LOGO")
	if brandLogo == "" && appRoot != "" {
		brandLogo = filepath.Join(appRoot, "assets", "branding", "opl-netfleet-logo.png")
	}
	return macos.RunDesktop(context.Background(), macos.DesktopOptions{
		Version:       version,
		StateDir:      *stateDir,
		RuntimeRoot:   runtimeRoot,
		AppRoot:       appRoot,
		WebRoot:       webRoot,
		BuiltinRoot:   builtinRoot,
		DashboardRoot: dashRoot,
		InstallScript: installScript,
		BrandLogoPath: brandLogo,
		ParentPID:     ppid,
	})
}

func runOpenWrtDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	socket := fs.String("socket", openwrt.DefaultDaemonSocket, "Unix socket path")
	httpAddr := fs.String("http", "", "optional loopback HTTP address")
	stateDir := fs.String("state-dir", "/etc/opl-netfleet", "OpenWrt state directory")
	bundleFile := fs.String("bundle-file", "", "base-v2 bundle path")
	probesFile := fs.String("probes-file", "", "probes.v1 package path")
	token := fs.String("token", "", "optional bearer token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return openwrt.RunDaemon(ctx, openwrt.DaemonOptions{
		Version:    version,
		StateDir:   *stateDir,
		SocketPath: *socket,
		HTTPAddr:   *httpAddr,
		BundleFile: *bundleFile,
		ProbesFile: *probesFile,
		Token:      *token,
	})
}

func runOpenWrtRPCD(args []string) error {
	fs := flag.NewFlagSet("rpcd", flag.ContinueOnError)
	socket := fs.String("socket", openwrt.DefaultDaemonSocket, "netfleetd daemon socket")
	stateDir := fs.String("state-dir", "/etc/opl-netfleet", "OpenWrt state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: netfleetd rpcd <method>")
	}
	out, err := openwrt.RunRPCD(context.Background(), *socket, *stateDir, fs.Arg(0), os.Stdin)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(out)
	return err
}

func runOpenWrtAction(args []string) error {
	fs := flag.NewFlagSet("action", flag.ContinueOnError)
	socket := fs.String("socket", openwrt.DefaultDaemonSocket, "netfleetd daemon socket")
	stateDir := fs.String("state-dir", "/etc/opl-netfleet", "OpenWrt state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: netfleetd action <validate|validate-schema|prepare-recovery|status|probe|compile|enable|disable>")
	}
	out, code := openwrt.RunAction(context.Background(), *socket, *stateDir, fs.Arg(0), fs.Args()[1:])
	if _, err := os.Stdout.Write(out); err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

func runOpenWrtGateway(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: netfleetd gateway <prepare|attach|cleanup|reconcile|status|watch>")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	gw := openwrt.NewGateway(openwrt.DefaultGatewayConfig())
	action := args[0]
	if action == "watch" {
		return gw.Watch(ctx)
	}
	var (
		res any
		err error
	)
	switch action {
	case "prepare":
		res, err = gw.Prepare(ctx)
	case "attach":
		res, err = gw.Attach(ctx)
	case "cleanup":
		if err = gw.Cleanup(ctx); err == nil {
			res = map[string]any{"clean": true}
		}
	case "reconcile":
		res, err = gw.Reconcile(ctx)
	case "status":
		res = gw.Status(ctx)
	default:
		return fmt.Errorf("unknown gateway action: %s", action)
	}
	if err != nil {
		writeJSON(map[string]any{"ok": false, "error": err.Error()})
		return err
	}
	writeJSON(map[string]any{"ok": true, "result": res})
	return nil
}

func runOpenWrtUpgrade(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	socket := fs.String("socket", openwrt.DefaultDaemonSocket, "netfleetd daemon socket")
	stateDir := fs.String("state-dir", "/etc/opl-netfleet", "OpenWrt state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: netfleetd upgrade <check|apply|rollback|status|policy|_commit>")
	}
	sub := fs.Arg(0)
	if sub == "_commit" {
		cfs := flag.NewFlagSet("_commit", flag.ContinueOnError)
		opID := cfs.String("op-id", "", "operation id")
		stageDir := cfs.String("stage-dir", "", "staged apk directory")
		cStateDir := cfs.String("state-dir", *stateDir, "OpenWrt state directory")
		targetVer := cfs.String("target", "", "target version")
		if err := cfs.Parse(fs.Args()[1:]); err != nil {
			return err
		}
		return openwrt.RunUpgradeCommit(context.Background(), *opID, *stageDir, *cStateDir, *targetVer)
	}
	out, code := openwrt.RunUpgradeCLI(context.Background(), *socket, *stateDir, sub, fs.Args()[1:])
	if _, err := os.Stdout.Write(out); err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

func runOpenWrtCloud(args []string) error {
	fs := flag.NewFlagSet("cloud", flag.ContinueOnError)
	socket := fs.String("socket", openwrt.DefaultDaemonSocket, "netfleetd daemon socket")
	stateDir := fs.String("state-dir", "/etc/opl-netfleet", "OpenWrt state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: netfleetd cloud <status|enroll|sync|disconnect>")
	}
	out, code := openwrt.RunCloudCLI(context.Background(), *socket, *stateDir, fs.Arg(0), fs.Args()[1:])
	if _, err := os.Stdout.Write(out); err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}
