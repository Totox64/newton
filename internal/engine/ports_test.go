package engine_test

import (
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"newton/internal/engine"
	"newton/internal/store"
)

// Review Focus 3 : une plage dont un port est déjà pris sur la machine n'est jamais donnée.
func TestAllocPortsSkipsBusy(t *testing.T) {
	// Not parallel: fixed ports, and SetListenForTest replaces a package variable.
	b := newBench(t)
	tk := b.ticket(t, "bug", "a")
	// Prend un port de la première plage libre pour la rendre inutilisable.
	first, err := b.e.AllocPortsForTest(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PortBase = 0 })
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(first+7))
	if err != nil {
		t.Skip("port occupé par ailleurs")
	}
	defer ln.Close()
	got, err := b.e.AllocPortsForTest(tk.ID)
	if err != nil || got == first || got%engine.PortSpan != 0 || got < engine.PortFirst || got+engine.PortSpan-1 > engine.PortLast {
		t.Fatal(got, err)
	}
	if again, _ := b.e.AllocPortsForTest(tk.ID); again != got {
		t.Fatal("la plage d'un ticket change :", again, got)
	}
}

func TestAllocPortsSkipsOtherTickets(t *testing.T) {
	// Not parallel: fixed ports, and SetListenForTest replaces a package variable.
	b := newBench(t)
	a, c := b.ticket(t, "bug", "a"), b.ticket(t, "bug", "c")
	pa, _ := b.e.AllocPortsForTest(a.ID)
	pc, _ := b.e.AllocPortsForTest(c.ID)
	if pa == pc || pa == 0 || pc == 0 {
		t.Fatal(pa, pc)
	}
}

func TestAllocPortsConcurrent(t *testing.T) {
	// Not parallel: fixed ports, and SetListenForTest replaces a package variable.
	b := newBench(t)
	var ids []int64
	for i := 0; i < 20; i++ {
		ids = append(ids, b.ticket(t, "bug", "t"+strconv.Itoa(i)).ID)
	}
	var mu sync.Mutex
	var bases []int
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := b.e.AllocPortsForTest(id)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			bases = append(bases, p)
			mu.Unlock()
		}()
	}
	wg.Wait()
	slices.Sort(bases)
	if len(slices.Compact(bases)) != 20 {
		t.Fatal("plages en double :", bases)
	}
}

func TestAgentGetsPorts(t *testing.T) {
	// Not parallel: fixed ports, and SetListenForTest replaces a package variable.
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.PortBase == 0 {
		t.Fatal("aucune plage attribuée")
	}
	want := "NEWTON_PORTS=" + strconv.Itoa(got.PortBase) + "-" + strconv.Itoa(got.PortBase+9)
	for _, agent := range []string{"analyste", "architecte"} {
		c := b.f.callsOf(agent)[0]
		if !slices.Contains(c.Env, want) || !strings.Contains(c.Prompt, "Ports réservés à ce ticket : "+strconv.Itoa(got.PortBase)) {
			t.Errorf("%s : plage absente (%v)", agent, c.Env)
		}
	}
}

func TestPortsFreeSeesIPv6AndWildcard(t *testing.T) {
	// Not parallel: fixed ports, and SetListenForTest replaces a package variable.
	if !engine.PortsFreeForTest(20000) {
		t.Skip("plage 20000-20009 occupée par ailleurs")
	}
	ln6, err := net.Listen("tcp", "[::1]:20003")
	if err != nil {
		t.Skip("pas d'IPv6")
	}
	if engine.PortsFreeForTest(20000) {
		t.Error("port pris sur [::1] jugé libre")
	}
	ln6.Close()
	ln0, err := net.Listen("tcp", "0.0.0.0:20005")
	if err != nil {
		t.Skip(err)
	}
	if engine.PortsFreeForTest(20000) {
		t.Error("port pris sur 0.0.0.0 jugé libre")
	}
	ln0.Close()
}

func TestPortsFreeWithoutIPv6(t *testing.T) {
	// Not parallel: SetListenForTest replaces a package variable.
	if !engine.PortsFreeForTest(20000) {
		t.Skip("plage 20000-20009 occupée par ailleurs")
	}
	defer engine.SetListenForTest(func(network, addr string) (net.Listener, error) {
		if strings.HasPrefix(addr, "[::1]") {
			return nil, &net.OpError{Op: "listen", Err: os.NewSyscallError("listen", syscall.EADDRNOTAVAIL)}
		}
		return net.Listen(network, addr)
	})()
	if !engine.PortsFreeForTest(20000) {
		t.Error("l'absence d'IPv6 rend la plage occupée")
	}
}
