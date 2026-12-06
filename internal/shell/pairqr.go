package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"rsc.io/qr"
)

// pairQR renders a pairing code as a QR code for the mobile app to scan: an
// SVG of black modules on white with a four-module quiet zone, so it stays
// crisp at any size and in dark mode.
func pairQR(code string) (ui.ImageSource, error) {
	q, err := qr.Encode(code, qr.L)
	if err != nil {
		return nil, err
	}
	const quiet = 4
	n := q.Size + 2*quiet
	var d strings.Builder
	for y := 0; y < q.Size; y++ {
		for x := 0; x < q.Size; x++ {
			if !q.Black(x, y) {
				continue
			}
			// Runs of black modules in a row become one rectangle.
			run := 1
			for x+run < q.Size && q.Black(x+run, y) {
				run++
			}
			fmt.Fprintf(&d, "M%d %dh%dv1h-%dz", x+quiet, y+quiet, run, run)
			x += run - 1
		}
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<rect width="%d" height="%d" fill="#ffffff"/><path fill="#000000" d="%s"/></svg>`,
		n*4, n*4, n, n, n, n, d.String())
	return ui.ParseSVG([]byte(svg))
}
