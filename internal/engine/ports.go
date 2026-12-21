package engine

import (
	"errors"
	"net"
	"strconv"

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
	for base := PortFirst; base+PortSpan-1 <= PortLast; base += PortSpan {
		if used[base] || !portsFree(base) {
			continue
		}
		if _, err := e.d.Store.UpdateTicket(ticketID, func(x *store.Ticket) { x.PortBase = base }); err != nil {
			return 0, err
		}
		return base, nil
	}
	return 0, errNoPorts
}

// portsFree dit si tous les ports de la plage peuvent être ouverts en écoute sur 127.0.0.1.
func portsFree(base int) bool {
	for p := base; p < base+PortSpan; p++ {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			return false
		}
		ln.Close()
	}
	return true
}

func portRange(base int) string {
	return strconv.Itoa(base) + "-" + strconv.Itoa(base+PortSpan-1)
}
