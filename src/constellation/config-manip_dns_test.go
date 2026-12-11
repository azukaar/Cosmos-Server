package constellation

// AdjustDNS resolves the names Cosmos puts in nebula's static_host_map when the
// tunnel starts, and writes what it gets next to the name.

import (
	"os"
	"strings"
	"testing"

	"github.com/azukaar/cosmos-server/src/utils"
	"github.com/natefinch/lumberjack"
)

func adjustLog(t *testing.T) *lumberjack.Logger {
	t.Helper()
	return &lumberjack.Logger{Filename: t.TempDir() + "/nebula.log"}
}

// A name that resolves keeps its name and gains the address. The name is what
// lets the tunnel follow the peer when the address moves; the address is what
// the tunnel dials without a resolver.
func TestAdjustDNS_KeepsTheNameAndAddsTheAddress(t *testing.T) {
	setupTestEnv(t, nil)
	writeTempYML(t, `static_host_map:
  192.168.201.1:
    - localhost:4242
`)
	if err := AdjustDNS(adjustLog(t)); err != nil {
		t.Fatal("AdjustDNS:", err)
	}

	got := destinationsOf(t, readTempYML(t), "192.168.201.1")
	if len(got) < 2 {
		t.Fatalf("destinations = %v, want the name and the address it resolved", got)
	}
	name := "localhost:4242"
	foundName := false
	foundAddr := false
	for _, d := range got {
		if d == name {
			foundName = true
		}
		if strings.HasPrefix(d, "127.") && strings.HasSuffix(d, ":4242") {
			foundAddr = true
		}
	}
	if !foundName {
		t.Errorf("destinations = %v, want %q kept: without it the tunnel cannot follow a move", got, name)
	}
	if !foundAddr {
		t.Errorf("destinations = %v, want a resolved loopback address beside the name", got)
	}
}

// A name that does not resolve keeps its name. It used to be dropped, and the
// entry was left empty: the peer lost every destination it had and never
// regained one, because the file was written once per tunnel start.
func TestAdjustDNS_KeepsTheNameWhenTheLookupFails(t *testing.T) {
	setupTestEnv(t, nil)
	name := "peer.no-such-record.test:4242"
	writeTempYML(t, "static_host_map:\n  192.168.201.1:\n    - "+name+"\n")
	if err := AdjustDNS(adjustLog(t)); err != nil {
		t.Fatal("AdjustDNS:", err)
	}

	got := destinationsOf(t, readTempYML(t), "192.168.201.1")
	for _, d := range got {
		if d == name {
			return
		}
	}
	t.Errorf("destinations = %v, want %q kept after a failed lookup", got, name)
}

// A destination that is already an address is left exactly as it is.
func TestAdjustDNS_LeavesAnAddressDestinationAlone(t *testing.T) {
	setupTestEnv(t, nil)
	writeTempYML(t, `static_host_map:
  192.168.201.1:
    - 203.0.113.7:4242
`)
	if err := AdjustDNS(adjustLog(t)); err != nil {
		t.Fatal("AdjustDNS:", err)
	}

	got := destinationsOf(t, readTempYML(t), "192.168.201.1")
	if len(got) != 1 || got[0] != "203.0.113.7:4242" {
		t.Errorf("destinations = %v, want [203.0.113.7:4242]", got)
	}
}

// AdjustDNS runs on the copy startNebula makes of nebula.yml, on every start of
// the tunnel; it does not touch the source.
func TestAdjustDNS_WritesTheCopyTheTunnelBootsFrom(t *testing.T) {
	setupTestEnv(t, nil)
	if err := ExportDefaultConfigToYAML(utils.CONFIGFOLDER + "nebula.yml"); err != nil {
		t.Fatal("ExportDefaultConfigToYAML:", err)
	}
	src, err := os.ReadFile(utils.CONFIGFOLDER + "nebula.yml")
	if err != nil {
		t.Fatal("read nebula.yml:", err)
	}
	if err := os.WriteFile(utils.CONFIGFOLDER+"nebula-temp.yml", src, 0600); err != nil {
		t.Fatal("seed nebula-temp.yml:", err)
	}
	if err := AdjustDNS(adjustLog(t)); err != nil {
		t.Fatal("AdjustDNS:", err)
	}

	after, err := os.ReadFile(utils.CONFIGFOLDER + "nebula.yml")
	if err != nil {
		t.Fatal("read nebula.yml after:", err)
	}
	if string(after) != string(src) {
		t.Errorf("nebula.yml changed: AdjustDNS only owns the copy the tunnel boots from")
	}
}
