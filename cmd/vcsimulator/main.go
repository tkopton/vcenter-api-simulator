// Command vcsimulator serves a simulated vCenter with vSAN ESA
// clusters on /sdk and /vsanHealth, for the vSAN host metrics management
// pack and the native vCenter adapter.
//
//	vcsimulator -scenario examples/scenarios/ten-clusters.yaml -data ./data -listen 0.0.0.0:8443
//
// The scenario file (package scenario) describes the inventory, who may log
// in, the certificate and the failure and latency knobs. The data directory
// holds the identity registry (registry.json) and, unless the scenario names
// a certificate, the self-signed key pair (tls/cert.pem, tls/key.pem); both
// persist across restarts so identities and the pinned certificate do not
// change. Without -scenario the built-in Phase 1 scenario (one four-host
// cluster) runs under -seed.
//
// Login takes the users of the scenario and of -username or VCSIM_USERNAME;
// -any-login explicitly permits any non-empty username and password. With
// none of these there is no published default password: the first account,
// administrator@vsphere.local, gets its password in the control console's
// first-run set-up, and nothing can sign in before then.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/sentania/vcenter-api-simulator/internal/admin"
	"github.com/sentania/vcenter-api-simulator/internal/catalog"
	"github.com/sentania/vcenter-api-simulator/internal/control"
	"github.com/sentania/vcenter-api-simulator/internal/querylog"
	"github.com/sentania/vcenter-api-simulator/internal/registry"
	"github.com/sentania/vcenter-api-simulator/internal/scenario"
	"github.com/sentania/vcenter-api-simulator/internal/scratch"
	"github.com/sentania/vcenter-api-simulator/internal/serve"
	"github.com/sentania/vcenter-api-simulator/internal/sim"
	"github.com/sentania/vcenter-api-simulator/internal/storage"
	"github.com/sentania/vcenter-api-simulator/internal/topology"
)

// version and commit are stamped by the release build (-ldflags -X).
var (
	version = "dev"
	commit  = "unknown"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	if err := run(); err != nil {
		if stopping.Load() {
			// Told to stop while still starting: the signal handler is
			// removing the temporary files and ends the process. The error
			// is the inventory build finding them gone, not a failed start.
			select {}
		}
		log.Fatal(err)
	}
}

// stopping is set when a stop signal arrives before the simulator serves.
var stopping atomic.Bool

// run serves until the process is told to stop. It returns instead of
// exiting so that everything it started is closed, and the temporary files
// removed, on an error as well as on a signal.
func run() error {
	var listen multi
	flag.Var(&listen, "listen", "address to serve HTTPS on (repeatable; default 0.0.0.0:8443)")
	scenarioPath := flag.String("scenario", "", "scenario file (YAML); default: the built-in one-cluster scenario")
	dataDir := flag.String("data", "", "directory for the identity registry and the self-signed certificate (env VCSIM_DATA; default data)")
	seed := flag.String("seed", "phase1", "identity seed for the built-in scenario (ignored with -scenario)")
	queryLog := flag.String("query-log", "", "enable full query capture to this JSONL path (may contain inventory identifiers)")
	queryLogBytes := flag.Int("query-log-max-bytes", 0, "bytes one log file may hold before it is gzipped and a new one started (0: default 4194304)")
	queryLogFiles := flag.Int("query-log-max-files", 0, "how many log files to keep at most, oldest deleted first (0: default 4)")
	queryLogTotal := flag.Int("query-log-max-total", 0, "total bytes the whole query log may take across its files (0: default 25165824, or the space the volume has)")
	unansweredStdout := flag.Bool("unanswered-stdout", false, "write unanswered requests as JSON lines to stdout")
	debugCapture := flag.Bool("debug-capture", true, "initially write the requests a tool makes about licensing and sign-on (/ls, /lookupservice, /sso-adminserver, /sts, POST /api and the session-ticket operations of /sdk) to stdout, with secrets scrubbed; the console's choice overrides this default")
	regenerate := flag.Bool("regenerate", false, "discard the identity registry (required after a seed change; ids change only if the seed did)")
	tlsManaged := flag.Bool("tls-managed", false, "the deployment manages the certificate pair in -tls-dir")
	tlsDir := flag.String("tls-dir", "", "directory holding the persisted self-signed certificate (default <data>/tls)")
	tlsCert := flag.String("tls-cert", "", "serve this certificate (PEM) instead of a self-signed one; needs -tls-key")
	tlsKey := flag.String("tls-key", "", "private key (PEM) for -tls-cert")
	names := flag.String("tls-names", "", "comma-separated extra DNS names or IPs for a newly created certificate")
	anyLogin := flag.Bool("any-login", false, "accept any nonempty vCenter user name and password")
	username := flag.String("username", "", "additional accepted user name (env VCSIM_USERNAME)")
	password := flag.String("password", "", "password for -username (env VCSIM_PASSWORD)")
	role := flag.String("role", "", "access of -username: administrator (default) or read-only (env VCSIM_ROLE)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	describe := flag.Bool("describe", false, "print the scenario's cardinality as JSON (clusters, hosts, VMs, devices, per cluster) and exit without serving; needs no data directory")
	adminAddr := flag.String("admin", "127.0.0.1:9090", "address for the control console (plain HTTP; keep on loopback or behind TLS; empty disables; env VCSIM_ADMIN)")
	adminSecure := flag.Bool("admin-secure-cookie", false, "mark console session cookies Secure behind a TLS-terminating proxy")
	adminReset := flag.Bool("admin-reset", false, "remove the console password and exit; stop the console first")
	adminHosts := flag.String("admin-allowed-hosts", "", "comma-separated Host names the control console answers to besides localhost, 127.0.0.1 and ::1; any other Host gets 403 (env VCSIM_ADMIN_ALLOWED_HOSTS)")
	sessionTimeout := flag.Duration("session-timeout", 0, "idle session timeout (0: sessions never expire)")
	applianceDNS := flag.String("appliance-dns-servers", "", "comma-separated appliance DNS server IPs (default: /etc/resolv.conf)")
	applianceIPv4 := flag.String("appliance-ipv4", "", "appliance IPv4 address with prefix, e.g. 10.0.0.2/24 (default: local interface)")
	publicURL := flag.String("public-url", "", "the address tools should use, shown in the console (env VCSIM_PUBLIC_URL; default https://<name>:<port>)")
	lookupTrust := flag.String("lookup-trust-cert", "", "PEM file with the certificate tools see at the simulator's address when a proxy in front of it ends TLS; the lookup service names it as the certificate to trust instead of the simulator's own (env VCSIM_LOOKUP_TRUST_CERT)")
	reportURL := flag.String("report-url", "", "where the console sends people to report a request the simulator cannot answer (env VCSIM_REPORT_URL; default the project's new-issue page)")
	flag.Parse()
	adminSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "admin" {
			adminSet = true
		}
	})
	if v, ok := os.LookupEnv("VCSIM_ADMIN"); ok && !adminSet {
		*adminAddr = v
	}
	if *adminHosts == "" {
		*adminHosts = os.Getenv("VCSIM_ADMIN_ALLOWED_HOSTS")
	}
	if *username == "" {
		*username = os.Getenv("VCSIM_USERNAME")
	}
	if *password == "" {
		*password = os.Getenv("VCSIM_PASSWORD")
	}
	if *role == "" {
		*role = os.Getenv("VCSIM_ROLE")
	}
	if *publicURL == "" {
		*publicURL = os.Getenv("VCSIM_PUBLIC_URL")
	}
	if *reportURL == "" {
		*reportURL = os.Getenv("VCSIM_REPORT_URL")
	}
	if *lookupTrust == "" {
		*lookupTrust = os.Getenv("VCSIM_LOOKUP_TRUST_CERT")
	}
	if *role != "" && *role != "administrator" && *role != "read-only" {
		return errors.New("-role must be administrator or read-only")
	}
	if *dataDir == "" {
		// the container image sets VCSIM_DATA to its state volume so a
		// custom command line without -data still lands on writable storage
		*dataDir = os.Getenv("VCSIM_DATA")
	}
	if *dataDir == "" {
		*dataDir = "data"
	}
	if *adminReset {
		if err := os.Remove(filepath.Join(*dataDir, "console-password")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Println("console password removed; the next visitor can claim the console")
		return nil
	}
	if *showVersion {
		fmt.Printf("vcsimulator %s (%s)\n", version, commit)
		return nil
	}
	if len(listen) == 0 {
		listen = multi{"0.0.0.0:8443"}
	}

	var sc *scenario.Scenario
	var err error
	if *scenarioPath != "" {
		if sc, err = scenario.Load(*scenarioPath); err != nil {
			return err
		}
	} else {
		sc = scenario.Phase1(*seed)
	}

	if *describe {
		// the cardinality the scenario materializes, for scripts that need
		// the expected counts (the acceptance harness, projections)
		if err := json.NewEncoder(os.Stdout).Encode(describeTopology(topology.Generate(sc, registry.InMemory(sc.Seed)))); err != nil {
			return err
		}
		return nil
	}
	// Listen for the signal before the inventory is built: a large one takes
	// a while, and a stop during the build must clean up too. Once serving,
	// the signal ends run and its deferred calls close everything.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	// Everything the simulated vCenter writes to temporary storage goes in
	// one directory named for this instance: removed on the way out, and
	// emptied here when a killed run left it behind.
	tmp, err := scratch.Open(*dataDir)
	if err != nil {
		return err
	}
	defer tmp.Close()
	if err := tmp.Use(); err != nil {
		return err
	}
	serving, stop := make(chan struct{}), make(chan struct{})
	go func() {
		<-sig
		// a second signal ends the process at once
		signal.Stop(sig)
		select {
		case <-serving:
			close(stop)
		default:
			stopping.Store(true)
			tmp.Close()
			os.Exit(0)
		}
	}()

	cert, err := certificate(sc, *dataDir, *tlsDir, *tlsCert, *tlsKey, *names, *tlsManaged)
	if err != nil {
		return err
	}
	if _, err := sc.Credentials(); err != nil {
		return err
	}
	extra := map[string]string{}
	if *username != "" {
		// the flag/env user joins the scenario's users
		extra[*username] = *password
	}

	// Serve health and discovery before the potentially large inventory build.
	vc, err := sc.VCenterVersion()
	if err != nil {
		return err
	}
	vimVersions := func(vc scenario.Version) string {
		return sim.VimVersions(catalog.MustLoad().VimServiceVersions, vc.APIVersion)
	}
	health := &serve.Health{}
	health.SetVersions(vimVersions(vc))
	ls, err := serve.Listen(listen, health, cert)
	if err != nil {
		return err
	}
	defer ls.Close()
	start := time.Now()
	ctl, err := control.New(control.Options{
		Scenario: sc, SourceHash: sourceHash(*scenarioPath, sc), DataDir: *dataDir, Regenerate: *regenerate,
		Credentials: extra, CredentialRole: *role, SessionTimeout: *sessionTimeout, AnyLogin: *anyLogin, Certificate: cert,
		Version: version, Commit: commit, Endpoint: endpointName(*names), APIAddrs: listen, AdminAddr: *adminAddr,
		ApplianceNetwork: sim.ApplianceNetwork{DNSServers: splitNonempty(*applianceDNS), IPv4: *applianceIPv4},
		PublicURL:        *publicURL, ReportURL: *reportURL, LookupTrustFile: *lookupTrust,
		Resolved: func(effective *scenario.Scenario) {
			if vc, err := effective.VCenterVersion(); err == nil {
				health.SetVersions(vimVersions(vc))
			}
		},
	})
	if err != nil {
		return err
	}
	defer ctl.Close()

	capture, err := querylog.NewCapture(*dataDir, *queryLog, querylog.Settings{Full: *queryLog != "", Unanswered: true, Stdout: *unansweredStdout, Debug: *debugCapture}, os.Stdout, volumeBytes(*dataDir),
		querylog.Limits{MaxFileBytes: int64(*queryLogBytes), MaxFiles: *queryLogFiles, MaxTotal: int64(*queryLogTotal)})
	if err != nil && !storage.Full(err) {
		return err
	}
	var handler http.Handler = ctl
	if err != nil {
		log.Printf("startup: data volume full; continuing to serve without query capture; free space or enlarge the volume and restart to restore capture: %v", err)
	} else {
		ctl.Capture = capture
		handler = capture.Wrap(ctl)
	}
	health.Install(handler, ctl.Probe())

	var adminSrv *http.Server
	if *adminAddr != "" {
		ln, err := net.Listen("tcp", *adminAddr)
		switch {
		case err != nil && adminSet:
			return err
		case err != nil:
			// the default address is taken (another instance on this host):
			// the API still serves, the console is off
			fmt.Printf("vcsimulator: control console not started: %v (set -admin to another address)\n", err)
			*adminAddr = ""
		default:
			adminHandler, err := admin.ProtectedHandler(ctl, strings.Split(*adminHosts, ","), *dataDir, os.Getenv("VCSIM_ADMIN_PASSWORD"), *adminSecure)
			if err != nil {
				return err
			}
			adminSrv = &http.Server{Handler: adminHandler, ReadHeaderTimeout: 30 * time.Second}
			go func() {
				if err := adminSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					fmt.Println("admin:", err)
				}
			}()
			defer adminSrv.Close()
			*adminAddr = ln.Addr().String()
		}
	}

	fmt.Printf("vcsimulator: %s (%s)\n", version, commit)
	for _, line := range ctl.Banner(time.Since(start)) {
		fmt.Println("vcsimulator: " + line)
	}
	fmt.Printf("vcsimulator: %s\n", loginMode(ctl.LoginUsers()))
	if ctl.AccountNeeded() && *adminAddr == "" {
		fmt.Println("vcsimulator: nothing can sign in: start with -username and -password (or VCSIM_USERNAME and VCSIM_PASSWORD), or turn the control console on and choose the password there")
	}
	for _, a := range ls.Addrs {
		fmt.Printf("vcsimulator: listening on https://%s/sdk and /vsanHealth\n", a)
	}
	if *adminAddr != "" {
		fmt.Printf("vcsimulator: control console on http://%s/ (login required; %s)\n", *adminAddr, adminNote(*adminAddr))
	}
	// machine-readable form of the same counts, for the benchmark harness
	desc := describeTopology(topology.Generate(sc, registry.InMemory(sc.Seed)))
	for _, a := range ls.Addrs {
		fmt.Printf("VCSIM_JSON %s\n", jsonLine(desc, a))
	}

	close(serving)
	<-stop
	return nil
}

// volumeBytes is the capacity of the state volume in bytes, so the log's cap
// can be limited to the space the volume actually has. A claim whose capacity
// cannot be read gives 0, which means "use the default cap".
func volumeBytes(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Blocks == 0 {
		return 0
	}
	return int64(st.Blocks) * int64(st.Bsize)
}

// sourceHash identifies the scenario the process started from, so a saved
// console state is dropped when the operator edits the file.
func sourceHash(path string, sc *scenario.Scenario) string {
	if path == "" {
		return "builtin:" + sc.Seed
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "file:" + path
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// endpointName is the host name shown as the API endpoint: the first
// extra certificate name, else the machine's.
func endpointName(names string) string {
	for _, n := range strings.Split(names, ",") {
		if n = strings.TrimSpace(n); n != "" {
			return n
		}
	}
	if h, err := os.Hostname(); err == nil {
		return h
	}
	return "localhost"
}

func adminNote(addr string) string {
	host, _, _ := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return "loopback only"
	}
	return "reachable beyond this host: use TLS when accessing remotely"
}

func loginMode(users []string, anyone bool) string {
	switch {
	case anyone:
		return "login accepts any user name and password"
	case len(users) == 0:
		return "login has no account yet: open the control console to choose the password of " + control.DefaultUsername
	}
	return fmt.Sprintf("login restricted to %d user(s)", len(users))
}

// certificate picks the key pair: flags over the scenario, a provided pair
// over a persisted self-signed one.
func certificate(sc *scenario.Scenario, dataDir, tlsDir, certFile, keyFile, names string, managed bool) (*serve.Certificate, error) {
	if certFile != "" {
		cert, err := serve.LoadCertificateFiles(certFile, keyFile)
		if err == nil {
			cert.MarkManaged()
		}
		return cert, err
	}
	if tlsDir == "" {
		tlsDir = sc.TLS.Dir
	}
	if tlsDir == "" {
		tlsDir = filepath.Join(dataDir, "tls")
	}
	if managed {
		cert, err := serve.LoadCertificateFiles(filepath.Join(tlsDir, "cert.pem"), filepath.Join(tlsDir, "key.pem"))
		if err == nil {
			cert.MarkManaged()
		}
		return cert, err
	}
	if sc.TLS.CertFile != "" {
		cert, err := serve.LoadCertificateFiles(sc.TLS.CertFile, sc.TLS.KeyFile)
		if err == nil {
			cert.MarkManaged()
		}
		return cert, err
	}
	san := []string{"localhost", "127.0.0.1"}
	if h, err := os.Hostname(); err == nil {
		san = append(san, h)
	}
	san = append(san, sc.TLS.Names...)
	for _, n := range strings.Split(names, ",") {
		if n = strings.TrimSpace(n); n != "" {
			san = append(san, n)
		}
	}
	cert, err := serve.LoadOrCreateCertificate(tlsDir, san)
	if err != nil {
		return nil, err
	}
	if err := cert.EnableConsole(dataDir); err != nil {
		return nil, err
	}
	return cert, nil
}

// jsonLine renders a description with the listen address.
func jsonLine(d description, addr string) string {
	d.Addr = addr
	b, err := json.Marshal(d)
	if err != nil {
		log.Fatal(err)
	}
	return string(b)
}

// description is what -describe and the startup line carry.
type description struct {
	Addr       string               `json:"addr,omitempty"`
	Seed       string               `json:"seed"`
	Clusters   int                  `json:"clusters"`
	Hosts      int                  `json:"hosts"`
	VMs        int                  `json:"vms"`
	Devices    int                  `json:"devices"`
	Per        []clusterDescription `json:"perCluster"`
	Projection *control.Projection  `json:"projection"`
}

type clusterDescription struct {
	Key            string `json:"key"`
	Hosts          int    `json:"hosts"`
	VMs            int    `json:"vms"`
	ClaimedDevices int    `json:"claimedDevices"`
	Threads        int    `json:"threads"`
	DomWorlds      int    `json:"domWorlds"`
	VsanPnics      int    `json:"vsanPnics"`
	Dedup          bool   `json:"dedup"`
}

func describeTopology(topo *topology.Topology) description {
	d := description{Seed: topo.Seed, Projection: control.Project(catalog.MustLoad(), topo)}
	d.Clusters, d.Hosts, d.VMs, d.Devices = topo.Counts()
	for _, c := range topo.Clusters() {
		claimed := 0
		for _, dev := range c.Hosts[0].Devices {
			if dev.Claimed {
				claimed++
			}
		}
		d.Per = append(d.Per, clusterDescription{
			Key: c.Key, Hosts: len(c.Hosts), VMs: len(c.VMs), ClaimedDevices: claimed,
			Threads: c.Spec.Host.Threads, DomWorlds: scenario.Int(c.Spec.Host.DomWorlds),
			VsanPnics: c.Spec.Host.VsanPnics, Dedup: c.Dedup,
		})
	}
	return d
}

func splitNonempty(value string) []string {
	var result []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}
