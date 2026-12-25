package core

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/xtls/xray-core/common/geodata"
	"google.golang.org/protobuf/proto"
)

// TestMain sets up minimal geosite.dat and geoip.dat stub files so that
// LoadJSONConfig can resolve geosite:/geoip: rules without the real data.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "xray-geodata-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	// Build minimal geosite.dat with stub domain entries.
	// Each entry must have at least one domain so that routing rules built
	// from these lookups are non-empty (xray-core rejects rules with no conditions).
	geosite := &geodata.GeoSiteList{
		Entry: []*geodata.GeoSite{
			{
				Code: "CATEGORY-RU",
				Domain: []*geodata.Domain{
					{Type: geodata.Domain_Domain, Value: "ru"},
				},
			},
			{
				Code: "TELEGRAM",
				Domain: []*geodata.Domain{
					{Type: geodata.Domain_Domain, Value: "telegram.org"},
				},
			},
			{
				Code: "YOUTUBE",
				Domain: []*geodata.Domain{
					{Type: geodata.Domain_Domain, Value: "youtube.com"},
				},
			},
			{
				Code: "WHATSAPP",
				Domain: []*geodata.Domain{
					{Type: geodata.Domain_Domain, Value: "whatsapp.net"},
				},
			},
		},
	}
	geositeBytes, err := proto.Marshal(geosite)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), geositeBytes, 0o644); err != nil {
		panic(err)
	}

	// Build minimal geoip.dat with stub CIDR entries.
	// Each entry must have at least one CIDR so routing rules are non-empty.
	geoip := &geodata.GeoIPList{
		Entry: []*geodata.GeoIP{
			{
				Code: "RU",
				Cidr: []*geodata.CIDR{ipv4CIDR("1.2.3.0", 24)},
			},
			{
				Code: "PRIVATE",
				Cidr: []*geodata.CIDR{
					ipv4CIDR("127.0.0.0", 8),
					ipv4CIDR("10.0.0.0", 8),
					ipv4CIDR("192.168.0.0", 16),
				},
			},
			{
				Code: "TELEGRAM",
				Cidr: []*geodata.CIDR{ipv4CIDR("149.154.160.0", 20)},
			},
			{
				Code: "FACEBOOK",
				Cidr: []*geodata.CIDR{ipv4CIDR("157.240.0.0", 16)},
			},
		},
	}
	geoipBytes, err := proto.Marshal(geoip)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "geoip.dat"), geoipBytes, 0o644); err != nil {
		panic(err)
	}

	// Tell xray-core where to find asset files.
	os.Setenv("XRAY_LOCATION_ASSET", dir)

	os.Exit(m.Run())
}

func ipv4CIDR(ip string, prefix uint32) *geodata.CIDR {
	return &geodata.CIDR{Ip: net.ParseIP(ip).To4(), Prefix: prefix}
}
