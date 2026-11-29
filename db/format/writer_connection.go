package format

import "fmt"

// SetActiveConnections sets the player/listener pairs saved at checkpoint.
func (w *Writer) SetActiveConnections(connections []ActiveConnection) {
	w.activeConnections = append([]ActiveConnection(nil), connections...)
}

func (w *Writer) writeActiveConnections() error {
	if err := w.writeIntLine("", int64(len(w.activeConnections)), " active connections with listeners"); err != nil {
		return err
	}
	for _, connection := range w.activeConnections {
		if _, err := fmt.Fprintf(w.w, "%d %d\n", connection.Player, connection.Listener); err != nil {
			return err
		}
	}
	return nil
}
