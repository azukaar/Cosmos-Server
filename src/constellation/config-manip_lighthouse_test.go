package constellation

// ExportLighthouseFromDB writes the peer list nebula dials, from the database.

import (
	"os"
	"testing"

	"github.com/azukaar/cosmos-server/src/utils"
	"gopkg.in/yaml.v2"
)

// deviceInDB leaves a node named cosmos-node, one lighthouse device published by
// hostname, and the default tunnel config in nebula-temp.yml.
func deviceInDB(t *testing.T, hostname string) {
	t.Helper()
	setupTestEnv(t, nil)

	if _, err := os.Stat(utils.CONFIGFOLDER); os.IsNotExist(err) {
		if err := os.MkdirAll(utils.CONFIGFOLDER, 0700); err != nil {
			t.Fatal("mkdir CONFIGFOLDER:", err)
		}
	}
	if err := ExportDefaultConfigToYAML(utils.CONFIGFOLDER + "nebula.yml"); err != nil {
		t.Fatal("ExportDefaultConfigToYAML:", err)
	}

	writeNebulaYML(t, map[string]interface{}{
		"cstln_device_name":   "cosmos-node",
		"cstln_api_key":       "key-cosmos-node",
		"cstln_ip":            "192.168.201.2/24",
		"cstln_is_lighthouse": false,
		"cstln_cosmos_node":   2,
	})

	if err := utils.CreateDevice(utils.ConstellationDevice{
		DeviceName:     "cosmos-lb",
		Nickname:       "cosmos-lb",
		IP:             "192.168.201.1",
		IsLighthouse:   true,
		CosmosNode:     2,
		PublicHostname: hostname,
		Port:           "4242",
	}); err != nil {
		t.Fatal("CreateDevice(cosmos-lb):", err)
	}

	// startNebula copies nebula.yml onto the file it edits
	src, err := os.ReadFile(utils.CONFIGFOLDER + "nebula.yml")
	if err != nil {
		t.Fatal("read nebula.yml:", err)
	}
	if err := os.WriteFile(utils.CONFIGFOLDER+"nebula-temp.yml", src, 0600); err != nil {
		t.Fatal("seed nebula-temp.yml:", err)
	}

}

// tunnelConfigFromDevice is the config the tunnel starts on.
func tunnelConfigFromDevice(t *testing.T, hostname string) map[string]interface{} {
	t.Helper()
	deviceInDB(t, hostname)
	if err := ExportLighthouseFromDB(); err != nil {
		t.Fatal("ExportLighthouseFromDB:", err)
	}
	return readTempYML(t)
}

func writeTempYML(t *testing.T, cfg string) {
	t.Helper()
	if err := os.WriteFile(utils.CONFIGFOLDER+"nebula-temp.yml", []byte(cfg), 0600); err != nil {
		t.Fatal("write nebula-temp.yml:", err)
	}
}

func readTempYML(t *testing.T) map[string]interface{} {
	t.Helper()
	b, err := os.ReadFile(utils.CONFIGFOLDER + "nebula-temp.yml")
	if err != nil {
		t.Fatal("read nebula-temp.yml:", err)
	}
	var m map[string]interface{}
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal("unmarshal nebula-temp.yml:", err)
	}
	return m
}

func destinationsOf(t *testing.T, cfg map[string]interface{}, vpnIP string) []string {
	t.Helper()
	shm, ok := cfg["static_host_map"].(map[interface{}]interface{})
	if !ok {
		t.Fatalf("static_host_map missing: %#v", cfg["static_host_map"])
	}
	for k, v := range shm {
		if k.(string) == vpnIP {
			return toStringList(v)
		}
	}
	return nil
}

// toStringList renders a static_host_map / lighthouse.hosts sequence.

func toStringList(v interface{}) []string {
	out := []string{}
	switch t := v.(type) {
	case []interface{}:
		for _, i := range t {
			out = append(out, i.(string))
		}
	case string:
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// A device published by a domain name is dialled by that name.
func TestExportLighthouseFromDB_KeepsTheDeviceHostname(t *testing.T) {
	cfg := tunnelConfigFromDevice(t, "vpn.example.com")

	got := destinationsOf(t, cfg, "192.168.201.1")
	want := "vpn.example.com:4242"
	found := false
	for _, d := range got {
		if d == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("destinations = %v, want %q included", got, want)
	}
}

// A device published by an address keeps that address.
func TestExportLighthouseFromDB_KeepsTheDeviceAddress(t *testing.T) {
	cfg := tunnelConfigFromDevice(t, "203.0.113.7")

	got := destinationsOf(t, cfg, "192.168.201.1")
	if len(got) != 1 || got[0] != "203.0.113.7:4242" {
		t.Fatalf("destinations = %v, want [203.0.113.7:4242]", got)
	}
}

// The sections ExportLighthouseFromDB does not own survive a rewrite.
func TestExportLighthouseFromDB_LeavesTheSectionsItDoesNotOwnAlone(t *testing.T) {
	deviceInDB(t, "vpn.example.com")
	// every section set to non-default values, so an overreaching rewrite shows
	writeTempYML(t, `pki:
  ca: /etc/cosmos/ca.crt
  cert: /etc/cosmos/cert.crt
  key: /etc/cosmos/cert.key
  blocklist: []
listen:
  host: 10.0.0.1
  port: 4243
logging:
  level: debug
  timestamp: true
lighthouse:
  am_lighthouse: false
  interval: 60
  hosts: []
static_host_map: {}
relay:
  am_relay: false
  use_relays: true
  relays: []
tun:
  dev: cosvpn
  mtu: 1400
punchy:
  punch: false
  respond: false
firewall:
  inbound:
    - port: 4242
      proto: udp
      host: 0.0.0.0/0
  outbound:
    - port: any
      proto: any
      host: any
`)
	if err := ExportLighthouseFromDB(); err != nil {
		t.Fatal("ExportLighthouseFromDB:", err)
	}
	cfg := readTempYML(t)

	if listen, ok := cfg["listen"].(map[interface{}]interface{}); !ok {
		t.Fatalf("listen section lost: %#v", cfg["listen"])
	} else if listen["host"] != "10.0.0.1" || listen["port"] != 4243 {
		t.Errorf("listen = %v, want 10.0.0.1:4243 left alone", listen)
	}
	if tun, ok := cfg["tun"].(map[interface{}]interface{}); !ok {
		t.Fatalf("tun section lost: %#v", cfg["tun"])
	} else if tun["dev"] != "cosvpn" || tun["mtu"] != 1400 {
		t.Errorf("tun = %v, want cosvpn/1400 left alone", tun)
	}
	if punchy, ok := cfg["punchy"].(map[interface{}]interface{}); !ok {
		t.Fatalf("punchy section lost: %#v", cfg["punchy"])
	} else if punchy["punch"] != false {
		t.Errorf("punchy = %v, want punch: false left alone", punchy)
	}
	if logging, ok := cfg["logging"].(map[interface{}]interface{}); !ok || logging["level"] != "debug" {
		t.Errorf("logging = %v, want level: debug left alone", cfg["logging"])
	}
	fw, ok := cfg["firewall"].(map[interface{}]interface{})
	if !ok {
		t.Fatalf("firewall section lost: %#v", cfg["firewall"])
	}
	rules, ok := fw["inbound"].([]interface{})
	if !ok || len(rules) != 1 {
		t.Errorf("firewall.inbound = %v, want the single rule left alone", fw["inbound"])
	}

	// the sections it owns come from the database
	if lh, ok := cfg["lighthouse"].(map[interface{}]interface{}); !ok {
		t.Fatalf("lighthouse section lost: %#v", cfg["lighthouse"])
	} else if hosts := toStringList(lh["hosts"]); len(hosts) != 1 || hosts[0] != "192.168.201.1" {
		t.Errorf("lighthouse.hosts = %v, want [192.168.201.1]", hosts)
	}
	if got := destinationsOf(t, cfg, "192.168.201.1"); len(got) != 1 || got[0] != "vpn.example.com:4242" {
		t.Errorf("static_host_map[192.168.201.1] = %v, want [vpn.example.com:4242]", got)
	}
}

// The peer list covers every device the database publishes.
func TestExportLighthouseFromDB_WritesThePeerListFromTheDatabase(t *testing.T) {
	tunnelConfigFromDevice(t, "vpn.example.com")

	if err := utils.CreateDevice(utils.ConstellationDevice{
		DeviceName: "cosmos-plain", Nickname: "cosmos-plain", IP: "192.168.201.3",
		CosmosNode: 2, PublicHostname: "192.168.68.53", Port: "4242",
	}); err != nil {
		t.Fatal("CreateDevice(cosmos-plain):", err)
	}
	if err := utils.CreateDevice(utils.ConstellationDevice{
		DeviceName: "cosmos-nonet", Nickname: "cosmos-nonet", IP: "192.168.201.4",
		CosmosNode: 2,
	}); err != nil {
		t.Fatal("CreateDevice(cosmos-nonet):", err)
	}
	if err := ExportLighthouseFromDB(); err != nil {
		t.Fatal("ExportLighthouseFromDB:", err)
	}
	cfg := readTempYML(t)

	if got := destinationsOf(t, cfg, "192.168.201.3"); len(got) != 1 || got[0] != "192.168.68.53:4242" {
		t.Errorf("static_host_map[192.168.201.3] = %v, want [192.168.68.53:4242]", got)
	}
	// rewriting the section keeps the devices written before it
	if got := destinationsOf(t, cfg, "192.168.201.1"); len(got) == 0 {
		t.Error("rewriting static_host_map dropped the lighthouse entry")
	}
	if lh, ok := cfg["lighthouse"].(map[interface{}]interface{}); ok {
		if hosts := toStringList(lh["hosts"]); len(hosts) == 0 {
			t.Error("lighthouse.hosts is empty")
		}
	}
}

// A config that has not been written yet is an error, not a silent pass.
func TestExportLighthouseFromDB_ReportsAMissingFile(t *testing.T) {
	setupTestEnv(t, nil)
	if err := ExportLighthouseFromDB(); err == nil {
		t.Fatal("ExportLighthouseFromDB on a missing nebula-temp.yml returned no error")
	}
}

// The file holds the node's key, so the write keeps it private.
func TestExportLighthouseFromDB_KeepsTheFilePrivate(t *testing.T) {
	deviceInDB(t, "vpn.example.com")
	if err := ExportLighthouseFromDB(); err != nil {
		t.Fatal("ExportLighthouseFromDB:", err)
	}
	fi, err := os.Stat(utils.CONFIGFOLDER + "nebula-temp.yml")
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Errorf("nebula-temp.yml mode = %o, want 0600", perm)
	}
}
