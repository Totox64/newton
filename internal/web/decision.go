package web

// A sheet opened from the board of its project carries that origin in its address (?de=kanban) and in its forms.

// boardOrigin is the only origin a sheet knows.
const boardOrigin = "kanban"

// boardSheetPath is the address of a sheet opened from the board, or the plain one.
func boardSheetPath(id int64, fromBoard bool) string {
	if fromBoard {
		return ticketPath(id) + "?de=" + boardOrigin
	}
	return ticketPath(id)
}
