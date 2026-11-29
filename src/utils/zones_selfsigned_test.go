package utils

import (
	"reflect"
	"testing"
)

func TestSelfSignedHostnames(t *testing.T) {
	wildcard := DNSZoneConfig{Zone: "domain.com", UseWildcardCertificate: true}
	plain := DNSZoneConfig{Zone: "domain.com"}

	for name, tc := range map[string]struct {
		zones []DNSZoneConfig
		hosts []string
		want  []string
	}{
		"wildcard zone hides its subdomains": {
			[]DNSZoneConfig{wildcard},
			[]string{"cosmos.domain.com", "jellyfin.domain.com", "sonarr.domain.com"},
			[]string{"domain.com", "*.domain.com"},
		},
		"wildcard zone keeps deeper hosts": {
			[]DNSZoneConfig{wildcard},
			[]string{"app.domain.com", "x.deep.domain.com"},
			[]string{"domain.com", "*.domain.com", "x.deep.domain.com"},
		},
		"plain zone lists its hosts": {
			[]DNSZoneConfig{plain},
			[]string{"b.domain.com", "a.domain.com"},
			[]string{"a.domain.com", "b.domain.com"},
		},
		"hosts outside any zone stay listed": {
			[]DNSZoneConfig{wildcard},
			[]string{"app.domain.com", "nas.local", "other.org"},
			[]string{"domain.com", "*.domain.com", "nas.local", "other.org"},
		},
		"ips and localhost stay listed": {
			nil,
			[]string{"192.168.1.10", "localhost"},
			[]string{"192.168.1.10", "localhost"},
		},
		"empty wildcard zone adds nothing": {
			[]DNSZoneConfig{wildcard},
			[]string{"other.org"},
			[]string{"other.org"},
		},
		"empty main hostname still yields a name": {
			nil,
			[]string{""},
			[]string{""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var config Config
			config.HTTPConfig.DNSZones = tc.zones

			got := SelfSignedHostnames(config, tc.hosts)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("SelfSignedHostnames = %v, want %v", got, tc.want)
			}
		})
	}
}

// collapsing must never drop a hostname from what the certificate serves
func TestSelfSignedHostnamesCoverEveryHost(t *testing.T) {
	var config Config
	config.HTTPConfig.DNSZones = []DNSZoneConfig{
		{Zone: "domain.com", UseWildcardCertificate: true},
		{Zone: "plain.org"},
	}
	hosts := []string{"domain.com", "app.domain.com", "x.deep.domain.com", "a.plain.org", "nas.local", "free.net", "192.168.1.10", "localhost"}

	got := SelfSignedHostnames(config, hosts)
	for _, host := range hosts {
		if !CertCovers(got, host) {
			t.Errorf("%s is not covered by %v", host, got)
		}
	}
}
