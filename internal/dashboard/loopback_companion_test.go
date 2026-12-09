package dashboard

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/testnet"
)

func TestAConfiguredPortReservesItsLoopbackCompanionOrRefuses(t *testing.T) {
	ip := testnet.NetworkHost
	var sockets testnet.Dashboard
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(probe.Addr().String())
	probe.Close()
	configured, _ := strconv.Atoi(port)

	ln, loopback, pending, err := listenDashboard(net.JoinHostPort(ip, port), configured, sockets.Listen)
	if err != nil {
		t.Fatal(err)
	}
	if pending != "" {
		t.Fatalf("unexpected pending bind %q", pending)
	}
	if loopback == nil || loopback.Addr().String() != "127.0.0.1:"+port {
		t.Fatalf("a configured port did not reserve its loopback companion: %v", loopback)
	}
	ln.Close()
	loopback.Close()

	busy, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { busy.Close() })
	ln, loopback, pending, err = listenDashboard(net.JoinHostPort(ip, port), configured, sockets.Listen)
	if ln != nil {
		ln.Close()
	}
	if loopback != nil {
		loopback.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "loopback companion 127.0.0.1:"+port) || ln != nil || loopback != nil || pending != "" {
		t.Fatalf("a bind whose loopback companion is occupied was not refused: err=%v ln=%v loopback=%v pending=%q", err, ln, loopback, pending)
	}

	if err := busy.Close(); err != nil {
		t.Fatal(err)
	}

	ln, loopback, pending, err = listenDashboard("127.0.0.1:"+port, configured, sockets.Listen)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if loopback != nil || pending != "" {
		if loopback != nil {
			loopback.Close()
		}
		t.Fatalf("a loopback bind reserved a companion it does not need (loopback=%v pending=%q)", loopback, pending)
	}
}
