package app

import "testing"

type trafficConnector struct{ fakeConnector }

func (trafficConnector) Traffic() (int64, int64) { return 10, 200 }

func TestServiceTraffic(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, sampleLink)
	svc.deps.Factory = func(ConnConfig) (Connector, error) { return &trafficConnector{}, nil }
	if tr := svc.Traffic(); tr.StartedAt != 0 {
		t.Fatalf("before connect: %+v", tr)
	}
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if tr := svc.Traffic(); tr.Up != 10 || tr.Down != 200 || tr.StartedAt <= 0 {
		t.Fatalf("traffic = %+v", tr)
	}
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if tr := svc.Traffic(); tr != (TrafficDTO{}) {
		t.Fatalf("after disconnect: %+v", tr)
	}
}
