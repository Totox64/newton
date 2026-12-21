package engine

import (
	"errors"
	"net"
	"strconv"
	"syscall"

	"newton/internal/store"
)

// Plages de ports réservées aux tickets : PortSpan ports consécutifs entre PortFirst et PortLast.
const (
	PortFirst = 20000
	PortLast  = 29999
	PortSpan  = 10
)

// errNoPorts : toutes les plages sont prises par d'autres tickets ou par des programmes de la machine.
var errNoPorts = errors.New("aucune plage de ports libre entre 20000 et 29999")

// allocPorts rend la plage du ticket, et lui en attribue une s'il n'en a pas : la plus petite plage libre,
// absente des autres tickets et dont tous les ports sont libres sur la machine. Une attribution à la fois.
func (e *Engine) allocPorts(ticketID int64) (int, error) {
	e.portMu.Lock()
	defer e.portMu.Unlock()
	t, err := e.d.Store.Ticket(ticketID)
	if err != nil {
		return 0, err
	}
	if t.PortBase != 0 {
		return t.PortBase, nil
	}
	used, err := e.d.Store.PortsInUse()
	if err != nil {
		return 0, err
	}
	base, err := e.freeBase(used)
	if err != nil {
		return 0, err
	}
	if _, err := e.d.Store.UpdateTicket(ticketID, func(x *store.Ticket) { x.PortBase = base }); err != nil {
		return 0, err
	}
	return base, nil
}

// freeBase rend la plus petite plage absente de used, non tenue par l'Éclaireur et libre sur la machine.
// À appeler sous portMu.
func (e *Engine) freeBase(used map[int]bool) (int, error) {
	for base := PortFirst; base+PortSpan-1 <= PortLast; base += PortSpan {
		if used[base] || e.heldPorts[base] || !portsFree(base) {
			continue
		}
		return base, nil
	}
	return 0, errNoPorts
}

// holdPorts tient une plage libre pour l'Éclaireur le temps de son exécution : aucun ticket ne la reçoit.
// release la rend ; elle est sûre à appeler plusieurs fois.
func (e *Engine) holdPorts() (base int, release func(), err error) {
	e.portMu.Lock()
	defer e.portMu.Unlock()
	used, err := e.d.Store.PortsInUse()
	if err != nil {
		return 0, nil, err
	}
	if base, err = e.freeBase(used); err != nil {
		return 0, nil, err
	}
	if e.heldPorts == nil {
		e.heldPorts = map[int]bool{}
	}
	e.heldPorts[base] = true
	return base, func() {
		e.portMu.Lock()
		delete(e.heldPorts, base)
		e.portMu.Unlock()
	}, nil
}

// listen est net.Listen ; les tests le remplacent.
var listen = net.Listen

// portsFree dit si tous les ports de la plage peuvent être ouverts en écoute sur 127.0.0.1, [::1] et 0.0.0.0 :
// Node écoute sur [::1] pour « localhost », et une écoute sur [::1] n'empêche pas d'ouvrir 127.0.0.1.
// Sans IPv6 sur la machine, l'absence de [::1] ne compte pas comme un port pris.
func portsFree(base int) bool {
	for p := base; p < base+PortSpan; p++ {
		for _, host := range []string{"127.0.0.1", "[::1]", "0.0.0.0"} {
			ln, err := listen("tcp", host+":"+strconv.Itoa(p))
			if err != nil {
				if host == "[::1]" && (errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT)) {
					continue
				}
				return false
			}
			ln.Close()
		}
	}
	return true
}

func portRange(base int) string {
	return strconv.Itoa(base) + "-" + strconv.Itoa(base+PortSpan-1)
}
