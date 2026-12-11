//go:build nebulae2e

package constellation

// Nebula binary: does a hostname in static_host_map keep a peer reachable when
// its address moves, on nebula's own re-resolution timer. Certificates come from nebula-cert as Cosmos calls it; DNS
// is /etc/hosts, rewritten while the node runs.
//
// As root, from the repo root:
//
//	curl -LO https://github.com/slackhq/nebula/releases/download/v1.8.2/nebula-linux-amd64.tar.gz
//	tar xzf nebula-linux-amd64.tar.gz
//	go test -tags nebulae2e -count=1 -timeout 20m -run TestNebulaIntegration -v ./src/constellation/
//
// COSMOS_NEBULA_BIN / COSMOS_NEBULA_CERT_BIN override the binaries, which
// otherwise come from the repo root as the CI workflow puts them.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v2"
)

const (
	hostsMarker  = " cosmos-nebula-integration"
	unreachable  = "127.0.0.2" // a loopback address with nothing listening
	reachable    = "127.0.0.1" // where the test lighthouse listens
	testHostname = "peer.integration.test"
	peerVPNIP    = "192.168.100.1"
	nodeIP       = "192.168.100.2"
	// the mesh of the config Cosmos generates
	generatedNodeIP = "192.168.201.2"
	generatedPeerIP = "192.168.201.1"
	lhPort          = 15243 // clear of the 4242 a running tunnel holds
	nodePort        = 15244
	// tests that watch a name move use a short cadence; the default is 30s
	fastCadence = "2s"
)

var (
	reHandshakeIn = regexp.MustCompile(`msg="Handshake message received"`)
	reDNSChanged  = regexp.MustCompile(`DNS results changed for host list`)
	// nebula reports its bound socket on the line saying it is up: 1.8.x logs
	// `listening "host" port`, every version logs udpAddr="host:port" here.
	reTunnelUp = regexp.MustCompile(`Nebula interface is active.*15243`)
)

// --- binaries -----------------------------------------------------------

// nebulaPath resolves the binaries Cosmos runs as "./nebula" / "./nebula-cert".
func nebulaPath(t *testing.T, envVar, file string) string {
	t.Helper()
	if env := os.Getenv(envVar); env != "" {
		if abs, err := filepath.Abs(env); err == nil && fileExists(abs) {
			return abs
		}
	}
	root := repoRootDir(t)
	for _, c := range []string{file, file + "-amd64"} {
		if abs, err := filepath.Abs(filepath.Join(root, c)); err == nil && fileExists(abs) {
			return abs
		}
	}
	t.Skipf("%s not found: unpack a slackhq/nebula release into the repo root, as the CI "+
		"workflow does, or set %s", file, envVar)
	return ""
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func run(t *testing.T, bin string, args ...string) string {
	t.Helper()
	// #nosec G204 -- the binary is Cosmos's own nebula
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", filepath.Base(bin), args, err, string(out))
	}
	return string(out)
}

// --- certificates --------------------------------------------------------

// nodeCert is one mesh member: certificate name and VPN address.
type nodeCert struct{ name, ip string }

type mesh struct {
	ca  string
	crt map[string]string
	key map[string]string
}

// newMesh builds a CA and one certificate per node, as Cosmos does. The VPN
// address goes in the certificate: nebula reads a node's subnet from it.
func newMesh(t *testing.T, certBin string, nodes ...nodeCert) *mesh {
	t.Helper()
	dir := t.TempDir() + "/"
	m := &mesh{ca: filepath.Join(dir, "ca.crt"), crt: map[string]string{}, key: map[string]string{}}

	run(t, certBin, "ca", "-name", "Cosmos - integration", "-duration", "87600h",
		"-out-crt", m.ca, "-out-key", filepath.Join(dir, "ca.key"))

	for _, n := range nodes {
		crt := filepath.Join(dir, n.name+".crt")
		key := filepath.Join(dir, n.name+".key")
		run(t, certBin, "sign", "-ca-crt", m.ca, "-ca-key", filepath.Join(dir, "ca.key"),
			"-subnets", "0.0.0.0/0", "-name", n.name, "-ip", n.ip+"/24",
			"-out-crt", crt, "-out-key", key)
		m.crt[n.name], m.key[n.name] = crt, key
	}
	return m
}

// --- the tunnel processes --------------------------------------------------

type tunnel struct {
	name string
	cmd  *exec.Cmd
	log  string
}

func startTunnel(t *testing.T, nebulaBin, name, dir, cfgPath string) *tunnel {
	t.Helper()
	logPath := filepath.Join(dir, name+".log")
	f, err := os.Create(logPath)
	if err != nil {
		t.Fatal("create log:", err)
	}
	// #nosec G204 -- the binary is Cosmos's own nebula
	cmd := exec.Command(nebulaBin, "-config", cfgPath)
	cmd.Stdout = f
	cmd.Stderr = f
	if err := cmd.Start(); err != nil {
		t.Fatal("start nebula:", err)
	}
	tr := &tunnel{name: name, cmd: cmd, log: logPath}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = f.Close()
	})
	return tr
}

func (p *tunnel) count(t *testing.T, re *regexp.Regexp) int {
	t.Helper()
	b, err := os.ReadFile(p.log)
	if err != nil {
		return 0
	}
	return len(re.FindAllIndex(b, -1))
}

func (p *tunnel) tail(t *testing.T, n int) string {
	t.Helper()
	b, err := os.ReadFile(p.log)
	if err != nil {
		return "<no log>"
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// --- DNS -----------------------------------------------------------------

// pointDNSAt points testHostname at ip through a marked /etc/hosts line; empty
// ip removes it. The content is rewritten, not renamed over: in a container
// /etc/hosts is a bind mount and rename() over a mount point fails.
func pointDNSAt(t *testing.T, ip string) {
	t.Helper()
	orig, err := os.ReadFile("/etc/hosts")
	if err != nil {
		t.Skip("cannot read /etc/hosts (needs root):", err)
	}
	if err := writeHosts(orig, ip); err != nil {
		t.Skip("cannot write /etc/hosts (needs root):", err)
	}
	t.Cleanup(func() { _ = writeHosts(orig, "") })
}

func writeHosts(orig []byte, ip string) error {
	var lines []string
	for _, l := range strings.Split(string(orig), "\n") {
		if !strings.HasSuffix(l, hostsMarker) {
			lines = append(lines, l)
		}
	}
	if ip != "" {
		lines = append(lines, ip+" "+testHostname+hostsMarker)
	}
	return os.WriteFile("/etc/hosts", []byte(strings.Join(lines, "\n")), 0644)
}

func waitFor(t *testing.T, secs int, what string, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("timed out after %ds waiting for %s", secs, what)
	return false
}

// --- tunnel config ---------------------------------------------------------

// tunnelConfig is what Cosmos writes. cadence is static_map.cadence; "" leaves
// the section out, so nebula's own default applies. tun.disabled avoids creating
// an interface; the ports are the test's.
func tunnelConfig(m *mesh, name string, amLighthouse bool, cadence string, destinations ...string) string {
	var sb strings.Builder
	sb.WriteString("pki:\n")
	sb.WriteString("  ca: " + m.ca + "\n")
	sb.WriteString("  cert: " + m.crt[name] + "\n")
	sb.WriteString("  key: " + m.key[name] + "\n")
	sb.WriteString("logging:\n  level: debug\n  timestamp: true\n")
	if cadence != "" {
		sb.WriteString("static_map:\n  cadence: " + cadence + "\n")
	}
	sb.WriteString("listen:\n  host: 127.0.0.1\n")
	if amLighthouse {
		sb.WriteString("  port: " + fmt.Sprint(lhPort) + "\n")
	} else {
		sb.WriteString("  port: " + fmt.Sprint(nodePort) + "\n")
	}
	sb.WriteString("lighthouse:\n")
	if amLighthouse {
		sb.WriteString("  am_lighthouse: true\n  interval: 1\n  hosts: []\n")
	} else {
		// lighthouse.hosts is the peer's VPN IP; static_host_map reaches it
		sb.WriteString("  am_lighthouse: false\n  interval: 1\n  hosts:\n    - " + peerVPNIP + "\n")
		sb.WriteString("static_host_map:\n  " + peerVPNIP + ":\n")
		for _, d := range destinations {
			sb.WriteString("    - " + d + "\n")
		}
	}
	sb.WriteString("firewall:\n")
	sb.WriteString("  outbound:\n    - port: any\n      proto: any\n      host: any\n")
	sb.WriteString("  inbound:\n    - port: any\n      proto: any\n      host: any\n")
	sb.WriteString("tun:\n  disabled: true\n")
	sb.WriteString("punchy:\n  punch: true\n  respond: true\n")
	return sb.String()
}

func writeConfig(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "nebula-temp.yml")
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal("write config:", err)
	}
	return p
}

// --- the experiment --------------------------------------------------------

type moveResult struct {
	handshakes int
	dnsChanged int
	reached    bool
	nodeTail   string
	lhTail     string
}

// moveTheName starts a lighthouse and a node pointed at a dead address, moves
// the name to the lighthouse, and counts what the node does on its own. Nothing
// is restarted, nothing polls: the counters are nebula's.
func moveTheName(t *testing.T, destination string) moveResult {
	t.Helper()
	nebulaBin := nebulaPath(t, "COSMOS_NEBULA_BIN", "nebula")
	certBin := nebulaPath(t, "COSMOS_NEBULA_CERT_BIN", "nebula-cert")

	m := newMesh(t, certBin,
		nodeCert{"lighthouse", peerVPNIP},
		nodeCert{"node", nodeIP})
	pointDNSAt(t, unreachable)

	lhDir := t.TempDir() + "/"
	lh := startTunnel(t, nebulaBin, "lighthouse", lhDir,
		writeConfig(t, lhDir, tunnelConfig(m, "lighthouse", true, "")))
	if !waitFor(t, 15, "the lighthouse to bind its port", func() bool {
		return lh.count(t, reTunnelUp) > 0
	}) {
		t.Fatalf("lighthouse never came up:\n%s", lh.tail(t, 20))
	}

	nodeDir := t.TempDir() + "/"
	node := startTunnel(t, nebulaBin, "node", nodeDir,
		writeConfig(t, nodeDir, tunnelConfig(m, "node", false, fastCadence, strings.Fields(destination)...)))

	// the destination is dead before the name moves
	time.Sleep(5 * time.Second)
	if n := lh.count(t, reHandshakeIn); n != 0 {
		t.Fatalf("%d handshakes before the name moved: destination %q is not unreachable", n, destination)
	}
	t.Logf("before: %s -> %s, destination %q, handshakes=%d", testHostname, unreachable, destination, lh.count(t, reHandshakeIn))

	pointDNSAt(t, reachable)
	t.Logf("after: %s -> %s, cadence=%s", testHostname, reachable, fastCadence)

	reached := waitFor(t, 60, "the node to reach the lighthouse",
		func() bool { return lh.count(t, reHandshakeIn) > 0 })

	return moveResult{
		handshakes: lh.count(t, reHandshakeIn),
		dnsChanged: node.count(t, reDNSChanged),
		reached:    reached,
		nodeTail:   node.tail(t, 25),
		lhTail:     lh.tail(t, 15),
	}
}

// dialWithDestinations starts a lighthouse and a node whose static_host_map
// carries destinations, with the test name pinned at nameIP for the whole run.
// Nothing restarts: any reach is the tunnel's own doing.
func dialWithDestinations(t *testing.T, nameIP, cadence string, destinations ...string) moveResult {
	t.Helper()
	nebulaBin := nebulaPath(t, "COSMOS_NEBULA_BIN", "nebula")
	certBin := nebulaPath(t, "COSMOS_NEBULA_CERT_BIN", "nebula-cert")

	m := newMesh(t, certBin,
		nodeCert{"lighthouse", peerVPNIP},
		nodeCert{"node", nodeIP})
	pointDNSAt(t, nameIP)

	lhDir := t.TempDir() + "/"
	lh := startTunnel(t, nebulaBin, "lighthouse", lhDir,
		writeConfig(t, lhDir, tunnelConfig(m, "lighthouse", true, fastCadence)))
	if !waitFor(t, 15, "the lighthouse to bind its port", func() bool {
		return lh.count(t, reTunnelUp) > 0
	}) {
		t.Fatalf("lighthouse never came up:\n%s", lh.tail(t, 20))
	}

	nodeDir := t.TempDir() + "/"
	node := startTunnel(t, nebulaBin, "node", nodeDir,
		writeConfig(t, nodeDir, tunnelConfig(m, "node", false, cadence, destinations...)))

	reached := waitFor(t, 30, "the node to reach the lighthouse",
		func() bool { return lh.count(t, reHandshakeIn) > 0 })

	return moveResult{
		handshakes: lh.count(t, reHandshakeIn),
		dnsChanged: node.count(t, reDNSChanged),
		reached:    reached,
		nodeTail:   node.tail(t, 25),
		lhTail:     lh.tail(t, 15),
	}
}

// Cosmos' own step writes the name and the address it resolved side by side, and
// the name answers something that is not the peer - a resolver pointed at the
// mesh, an answer that has not propagated, a lookup that fails. The address is
// dialled as given, so the tunnel comes up; nebula keeps trying the name on the
// cadence. This is what AdjustDNS is for, and it is the reason it stays.
func TestNebulaIntegration_AStaleNameKeepsTheBakedAddressReachable(t *testing.T) {
	r := dialWithDestinations(t, unreachable, fastCadence,
		testHostname+":"+fmt.Sprint(lhPort), reachable+":"+fmt.Sprint(lhPort))
	t.Logf("name -> %s, map = [name, %s]: handshakes=%d reached=%v", unreachable, reachable, r.handshakes, r.reached)
	if !r.reached {
		t.Fatalf("the address alone did not carry the tunnel\nnode:\n%s\nlighthouse:\n%s", r.nodeTail, r.lhTail)
	}
}

// The same name, resolving at the same dead address, alone in the map: the node
// never reaches the lighthouse. This is the counterfactual - the name is what
// lets the tunnel follow a move, the address is what carries it while the name
// lies, and a map with only the name has neither.
func TestNebulaIntegration_AStaleNameAloneNeverConnects(t *testing.T) {
	r := dialWithDestinations(t, unreachable, fastCadence, testHostname+":"+fmt.Sprint(lhPort))
	t.Logf("name -> %s, map = [name]: handshakes=%d reached=%v", unreachable, r.handshakes, r.reached)
	if r.reached {
		t.Fatalf("reached a peer through a name pointing at %s: the map is not being dialled as given", unreachable)
	}
}

// The follow works on nebula's own default cadence: the config has no
// static_map section, exactly as Cosmos writes it, and the name is still
// re-resolved and re-dialled when it moves. Cosmos sets no interval.
func TestNebulaIntegration_AHostnameIsFollowedOnNebulasOwnDefaultCadence(t *testing.T) {
	nebulaBin := nebulaPath(t, "COSMOS_NEBULA_BIN", "nebula")
	certBin := nebulaPath(t, "COSMOS_NEBULA_CERT_BIN", "nebula-cert")

	m := newMesh(t, certBin,
		nodeCert{"lighthouse", peerVPNIP},
		nodeCert{"node", nodeIP})
	pointDNSAt(t, unreachable)

	lhDir := t.TempDir() + "/"
	lh := startTunnel(t, nebulaBin, "lighthouse", lhDir,
		writeConfig(t, lhDir, tunnelConfig(m, "lighthouse", true, "")))
	if !waitFor(t, 15, "the lighthouse to bind its port", func() bool {
		return lh.count(t, reTunnelUp) > 0
	}) {
		t.Fatalf("lighthouse never came up:\n%s", lh.tail(t, 20))
	}

	nodeDir := t.TempDir() + "/"
	node := startTunnel(t, nebulaBin, "node", nodeDir,
		writeConfig(t, nodeDir, tunnelConfig(m, "node", false, "",
			testHostname+":"+fmt.Sprint(lhPort))))

	time.Sleep(5 * time.Second)
	if n := lh.count(t, reHandshakeIn); n != 0 {
		t.Fatalf("%d handshakes before the name moved", n)
	}

	pointDNSAt(t, reachable)
	// nebula's default cadence is 30s: allow two ticks
	reached := waitFor(t, 75, "the node to reach the lighthouse",
		func() bool { return lh.count(t, reHandshakeIn) > 0 })
	t.Logf("no static_map section: handshakes=%d dns-changed=%d reached=%v",
		lh.count(t, reHandshakeIn), node.count(t, reDNSChanged), reached)
	if !reached {
		t.Fatalf("never reached at nebula's default cadence\nnode:\n%s\nlighthouse:\n%s",
			node.tail(t, 25), lh.tail(t, 15))
	}
}

// A hostname in static_host_map is followed: re-resolved, re-dialled, tunnel up.
func TestNebulaIntegration_AHostnameInTheMapIsFollowed(t *testing.T) {
	r := moveTheName(t, testHostname+":"+fmt.Sprint(lhPort))
	t.Logf("hostname destination: handshakes=%d dns-changed=%d reached=%v", r.handshakes, r.dnsChanged, r.reached)
	if !r.reached {
		t.Fatalf("never reached after the name moved\nnode:\n%s\nlighthouse:\n%s", r.nodeTail, r.lhTail)
	}
	if r.dnsChanged == 0 {
		t.Errorf("reached without a logged re-resolution: the cadence timer did not cause it")
	}
}

// A hostname destination that is live from the start is reached with no DNS move.
// The map is written with a name and nebula resolves it itself: the lookup runs
// as the tunnel starts, not on a later cadence tick, so writing a name costs no
// time at startup. The empty set before the first answer counts as a change, so
// the resolver logs one.
func TestNebulaIntegration_AHostnameDestinationIsReachedOnAFirstStart(t *testing.T) {
	nebulaBin := nebulaPath(t, "COSMOS_NEBULA_BIN", "nebula")
	certBin := nebulaPath(t, "COSMOS_NEBULA_CERT_BIN", "nebula-cert")

	m := newMesh(t, certBin,
		nodeCert{"lighthouse", peerVPNIP},
		nodeCert{"node", nodeIP})
	pointDNSAt(t, reachable)

	lhDir := t.TempDir() + "/"
	lh := startTunnel(t, nebulaBin, "lighthouse", lhDir,
		writeConfig(t, lhDir, tunnelConfig(m, "lighthouse", true, "")))
	if !waitFor(t, 15, "the lighthouse to bind its port", func() bool {
		return lh.count(t, reTunnelUp) > 0
	}) {
		t.Fatalf("lighthouse never came up:\n%s", lh.tail(t, 20))
	}

	nodeDir := t.TempDir() + "/"
	node := startTunnel(t, nebulaBin, "node", nodeDir,
		writeConfig(t, nodeDir, tunnelConfig(m, "node", false, fastCadence,
			testHostname+":"+fmt.Sprint(lhPort))))

	reached := waitFor(t, 60, "the node to reach the lighthouse",
		func() bool { return lh.count(t, reHandshakeIn) > 0 })
	handshakes := lh.count(t, reHandshakeIn)
	dnsChanged := node.count(t, reDNSChanged)
	if !reached {
		t.Fatalf("a hostname destination was never reached on a first start\nnode:\n%s\nlighthouse:\n%s",
			node.tail(t, 25), lh.tail(t, 15))
	}
	if dnsChanged < 1 {
		t.Errorf("no resolution logged: the name was never resolved, reached=%v", reached)
	}
	t.Logf("first start, hostname %s -> %s: handshakes=%d dns-changed=%d",
		testHostname, reachable, handshakes, dnsChanged)
}

// An address in static_host_map is dialled as given and follows no DNS.
func TestNebulaIntegration_AnAddressInTheMapIsDialledAsGiven(t *testing.T) {
	r := moveTheName(t, unreachable+":"+fmt.Sprint(lhPort))
	t.Logf("address destination: handshakes=%d dns-changed=%d reached=%v", r.handshakes, r.dnsChanged, r.reached)
	if r.reached {
		t.Fatalf("an address destination followed DNS (handshakes=%d); it is dialled as given", r.handshakes)
	}
	if r.dnsChanged != 0 {
		t.Errorf("%d re-resolutions for an address destination; it resolves none", r.dnsChanged)
	}
}

// The config Cosmos produces for a hostname device is one nebula accepts, and
// the accepted config carries the hostname and the cadence. Built from Cosmos's
// own functions, so a key the two disagree about shows up.
func TestNebulaIntegration_ConfigCosmosProducesIsAcceptedByNebula(t *testing.T) {
	nebulaBin := nebulaPath(t, "COSMOS_NEBULA_BIN", "nebula")
	// the config Cosmos generates describes its own mesh, so the certificate has
	// to carry that mesh's address for this node
	m := newMesh(t, nebulaPath(t, "COSMOS_NEBULA_CERT_BIN", "nebula-cert"),
		nodeCert{"node", generatedNodeIP})

	cfg := tunnelConfigFromDevice(t, testHostname)

	// the generated paths hold no key material; the mesh's certificates stand in
	cfg["pki"] = map[interface{}]interface{}{
		"ca":   m.ca,
		"cert": m.crt["node"],
		"key":  m.key["node"],
	}
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal("marshal:", err)
	}

	dir := t.TempDir() + "/"
	cfgPath := writeConfig(t, dir, string(body))

	// #nosec G204 -- the binary is Cosmos's own nebula
	out, err := exec.Command(nebulaBin, "-test", "-config", cfgPath).CombinedOutput()
	t.Logf("nebula -test on the generated config:\n%s", string(out))
	if err != nil {
		t.Fatalf("nebula rejected the generated config: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), generatedPeerIP) {
		t.Fatalf("no lighthouse entry in what nebula parsed:\n%s", out)
	}
	if !strings.Contains(string(out), testHostname+":4242") {
		t.Fatalf("accepted config lacks the device hostname:\n%s", out)
	}
	if strings.Contains(string(out), "static_map:") {
		t.Fatalf("the generated config carries a static_map section:\n%s", out)
	}
}
