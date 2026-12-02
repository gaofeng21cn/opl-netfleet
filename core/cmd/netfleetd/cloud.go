package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/api"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/platform/openwrt"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/sitesync"
)

func runCloudCommand(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: netfleetd cloud <status|enroll|bind|sync|adopt|disconnect> [flags]")
	}
	sub := args[0]
	fs := flag.NewFlagSet("cloud "+sub, flag.ContinueOnError)
	socket := fs.String("socket", openwrt.DefaultDaemonSocket, "netfleetd daemon socket")
	stateDir := fs.String("state-dir", "/etc/opl-netfleet", "NetFleet state directory")
	origin := fs.String("origin", "", "NetFleet Cloud origin URL")
	cloudOrigin := fs.String("cloud-origin", "", "OPL Cloud discovery origin URL")
	siteID := fs.String("site-id", "", "Cloud site ID")
	name := fs.String("name", "", "Cloud site display name")
	grantStdin := fs.Bool("grant-stdin", false, "Read grant_token or enroll JSON from stdin")
	tokenStdin := fs.Bool("token-stdin", false, "Read device_token or bind JSON from stdin")
	email := fs.String("email", "", "OPL Gateway account email")
	passwordStdin := fs.Bool("password-stdin", false, "Read password from stdin")
	totp := fs.String("totp", "", "2FA TOTP code")
	allowLoopback := fs.Bool("allow-loopback-http", false, "Allow loopback HTTP endpoints (tests only)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	readLimitedStdin := func() (string, error) {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 16384+1))
		if err != nil {
			return "", err
		}
		if len(raw) > 16384 {
			return "", errors.New("stdin_input_too_large")
		}
		return strings.TrimSpace(string(raw)), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var (
		method  string
		apiPath string
		reqBody any
	)

	switch sub {
	case "status":
		method, apiPath = http.MethodGet, "/v1/cloud"
	case "enroll":
		var req sitesync.EnrollRequest
		if *grantStdin {
			txt, err := readLimitedStdin()
			if err != nil {
				return emitCloudError(err)
			}
			var errParse error
			req, errParse = parseEnrollStdin(txt)
			if errParse != nil {
				return emitCloudError(errParse)
			}
		} else if *passwordStdin {
			txt, err := readLimitedStdin()
			if err != nil {
				return emitCloudError(err)
			}
			req.Password = txt
		}
		if *origin != "" {
			req.Origin = strings.TrimSpace(*origin)
		}
		if *cloudOrigin != "" {
			req.CloudOrigin = strings.TrimSpace(*cloudOrigin)
		}
		if *siteID != "" {
			req.SiteID = strings.TrimSpace(*siteID)
		}
		if *name != "" {
			req.Name = strings.TrimSpace(*name)
		}
		if *email != "" {
			req.Email = strings.TrimSpace(*email)
		}
		if *totp != "" {
			req.TOTPCode = strings.TrimSpace(*totp)
		}
		method, apiPath, reqBody = http.MethodPost, "/v1/cloud/enroll", req
	case "bind":
		var req sitesync.BindRequest
		if *tokenStdin {
			txt, err := readLimitedStdin()
			if err != nil {
				return emitCloudError(err)
			}
			var errParse error
			req, errParse = parseBindStdin(txt)
			if errParse != nil {
				return emitCloudError(errParse)
			}
		}
		if *origin != "" {
			req.Origin = strings.TrimSpace(*origin)
		}
		if *siteID != "" {
			req.SiteID = strings.TrimSpace(*siteID)
		}
		if *name != "" {
			req.Name = strings.TrimSpace(*name)
		}
		method, apiPath, reqBody = http.MethodPost, "/v1/cloud/bind", req
	case "sync":
		method, apiPath = http.MethodPost, "/v1/cloud/sync"
	case "adopt":
		method, apiPath = http.MethodPost, "/v1/cloud/adopt"
	case "disconnect":
		method, apiPath = http.MethodPost, "/v1/cloud/disconnect"
	default:
		return emitCloudError(errors.New("unknown_cloud_command"))
	}

	if handled, err := tryCloudDaemonSocket(ctx, *socket, method, apiPath, reqBody); handled {
		return err
	}

	// Offline fallback when netfleetd daemon is stopped (e.g. cold headless staging).
	mgr := sitesync.NewManager(sitesync.Options{
		StateDir:          *stateDir,
		AllowLoopbackHTTP: *allowLoopback,
	})
	switch sub {
	case "status":
		writeJSON(api.Envelope{OK: true, Result: mgr.Status(ctx)})
		return nil
	case "enroll":
		res, err := mgr.Enroll(ctx, reqBody.(sitesync.EnrollRequest))
		if err != nil {
			return emitCloudError(err)
		}
		writeJSON(api.Envelope{OK: true, Result: res})
		return nil
	case "bind":
		res, err := mgr.Bind(ctx, reqBody.(sitesync.BindRequest))
		if err != nil {
			return emitCloudError(err)
		}
		writeJSON(api.Envelope{OK: true, Result: res})
		return nil
	case "disconnect":
		if err := mgr.Disconnect(ctx); err != nil {
			return emitCloudError(err)
		}
		writeJSON(api.Envelope{OK: true, Result: mgr.Status(ctx)})
		return nil
	case "sync", "adopt":
		d, err := openwrt.NewDaemon(openwrt.DaemonOptions{
			StateDir:   *stateDir,
			SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("nf-cloud-%d.sock", os.Getpid())),
		})
		if err != nil {
			return emitCloudError(err)
		}
		out, rpcErr := d.DispatchRPC(ctx, "cloud_"+sub, nil)
		if d.Close(); rpcErr != nil {
			return emitCloudError(rpcErr)
		}
		writeJSON(api.Envelope{OK: true, Result: out})
		return nil
	default:
		return emitCloudError(errors.New("unknown_cloud_command"))
	}
}

func parseEnrollStdin(txt string) (sitesync.EnrollRequest, error) {
	var req sitesync.EnrollRequest
	if txt == "" {
		return req, errors.New("empty_enroll_stdin")
	}
	if strings.HasPrefix(txt, "{") {
		if json.Unmarshal([]byte(txt), &req) != nil {
			return req, errors.New("invalid_enroll_json")
		}
		return req, nil
	}
	req.GrantToken = txt
	return req, nil
}

func parseBindStdin(txt string) (sitesync.BindRequest, error) {
	var req sitesync.BindRequest
	if txt == "" {
		return req, errors.New("empty_token_stdin")
	}
	if strings.HasPrefix(txt, "{") {
		if json.Unmarshal([]byte(txt), &req) != nil {
			return req, errors.New("invalid_bind_json")
		}
		return req, nil
	}
	req.DeviceToken = txt
	return req, nil
}

func tryCloudDaemonSocket(ctx context.Context, sockPath, method, apiPath string, body any) (bool, error) {
	if _, err := os.Stat(sockPath); err != nil {
		return false, nil
	}
	cli := openwrt.UnixHTTPClient(sockPath, 35*time.Second)
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return true, emitCloudError(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+apiPath, r)
	if err != nil {
		return false, nil
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := cli.Do(req)
	if err != nil {
		return false, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var env api.Envelope
	if json.Unmarshal(raw, &env) != nil {
		return true, emitCloudError(errors.New("invalid_daemon_response"))
	}
	_, _ = os.Stdout.Write(append(bytes.TrimSpace(raw), '\n'))
	if !env.OK {
		return true, errors.New(env.Error)
	}
	return true, nil
}

func emitCloudError(err error) error {
	writeJSON(api.Envelope{OK: false, Error: err.Error()})
	return err
}
