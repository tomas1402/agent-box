package reloj

import "regexp"

// SinTicket es el valor de `caja alta --ticket` para un trabajo que no tiene work item.
const SinTicket = "ninguno"

// ticketNone es como se escribe SinTicket en la linea de comandos.
const ticketNone = "none"

var (
	soloNumero     = regexp.MustCompile(`^[0-9]+$`)
	numeroAlFrente = regexp.MustCompile(`^([0-9]+)(?:[^0-9].*)?$`)
)

// NumeroTicket es el work item al que se cuelgan el PR, el adjunto y el comentario, o
// vacío si el trabajo no tiene. El id de la caja no alcanza: un mismo WI puede tener una
// caja por repo (123-api, 123-web) y una caja puede no tener WI (arreglo-login). Lo dado
// en el alta gana; sin eso, el número con el que empieza el id.
func (w WI) NumeroTicket() string {
	switch {
	case w.Ticket == SinTicket:
		return ""
	case w.Ticket != "":
		return w.Ticket
	}
	if m := numeroAlFrente.FindStringSubmatch(w.ID); m != nil {
		return m[1]
	}
	return ""
}

// FijarTicket guarda lo que se dijo en el alta: un número, "none" (se guarda como
// SinTicket), o vacío (se deduce).
func FijarTicket(st Store, id, ticket string) error {
	if ticket == "" {
		return nil
	}
	if err := ValidarTicket(ticket); err != nil {
		return err
	}
	w, err := st.Load(id)
	if err != nil {
		return err
	}
	w.Ticket = ticket
	if ticket == ticketNone {
		w.Ticket = SinTicket
	}
	return st.Save(w)
}

func ValidarTicket(ticket string) error {
	if ticket == "" || ticket == ticketNone || soloNumero.MatchString(ticket) {
		return nil
	}
	return &Error{Codigo: "ticket_invalido", Mensaje: "--ticket is the work item number, or " + ticketNone}
}
