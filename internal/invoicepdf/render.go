// Package invoicepdf renders immutable Arcbridge A4 invoice revisions.
package invoicepdf

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/signintech/gopdf"
	"golang.org/x/image/font/sfnt"
)

// Version 1 assets are pinned with the template. Keep them for reprints.
//
//go:embed NotoSansSC-Regular.ttf
var font []byte

//go:embed arcbridge.png
var logo []byte

var face = sync.OnceValues(func() (*sfnt.Font, error) { return sfnt.Parse(font) })

func Supports(name string) bool {
	f, err := face()
	if err != nil {
		return false
	}
	var buf sfnt.Buffer
	for _, r := range name {
		gid, err := f.GlyphIndex(&buf, r)
		if err != nil || gid == 0 || r > 0xffff {
			return false
		}
	}
	return true
}

type page struct {
	gopdf.GoPdf
	err error
}

func (p *page) label(x, y float64, size int, s string, right bool) {
	if p.err != nil {
		return
	}
	if p.err = p.SetFont("noto", "", size); p.err != nil {
		return
	}
	if right {
		var w float64
		w, p.err = p.MeasureTextWidth(s)
		if p.err != nil {
			return
		}
		x -= w
	}
	p.SetXY(x, y)
	p.err = p.Text(s)
}

func (p *page) lines(y float64, size int, s string, maxLines int) {
	if p.err != nil {
		return
	}
	if p.err = p.SetFont("noto", "", size); p.err != nil {
		return
	}
	lines, err := p.SplitText(s, 478)
	if err != nil {
		p.err = err
		return
	}
	if len(lines) > maxLines {
		p.err = errors.New("invoice field overflow")
		return
	}
	for i, line := range lines {
		p.label(57, y+float64(i*(size+4)), size, line, false)
	}
}

func Render(r model.InvoiceRevision) ([]byte, error) {
	if r.Template != 1 || !Supports(r.Name) {
		return nil, model.ErrInvoiceInput
	}
	var p page
	p.Start(gopdf.Config{PageSize: *gopdf.PageSizeA4})
	p.AddPage()
	if err := p.AddTTFFontData("noto", font); err != nil {
		return nil, err
	}
	img, err := gopdf.ImageHolderByBytes(logo)
	if err != nil {
		return nil, err
	}
	if err = p.ImageByHolder(img, 57, 52, &gopdf.Rect{W: 180, H: 38.4}); err != nil {
		return nil, err
	}
	paid, err := decimal.NewFromString(r.Paid)
	if err != nil {
		return nil, err
	}
	refunded, err := decimal.NewFromString(r.Refunded)
	if err != nil {
		return nil, err
	}
	lost, err := decimal.NewFromString(r.ChargedBack)
	if err != nil {
		return nil, err
	}
	held, err := decimal.NewFromString(r.Held)
	if err != nil {
		return nil, err
	}
	net := paid.Sub(refunded).Sub(lost)
	status := "PAID"
	switch {
	case held.IsPositive():
		status = "Under dispute"
	case lost.IsPositive():
		status = "Chargeback"
	case net.IsZero():
		status = "Refunded"
	case refunded.IsPositive():
		status = "Partially refunded"
	}
	sg := time.FixedZone("SGT", 8*3600)
	p.SetStrokeColor(207, 204, 195)
	p.SetLineWidth(.65)
	p.SetTextColor(35, 34, 30)
	p.label(538, 60, 11, "Arcbridge FDE", true)
	p.SetTextColor(107, 103, 94)
	p.label(57, 108, 8, "FORWARD DEPLOYED ENGINEERING", false)
	p.label(538, 76, 10, "The Working Capitol, 1 Keong Saik Road,", true)
	p.label(538, 92, 10, "Singapore 089109", true)
	p.label(538, 108, 10, "arcbridgefde.win", true)
	p.Line(57, 130, 538, 130)
	p.SetTextColor(35, 34, 30)
	p.label(57, 180, 30, "Invoice", false)
	p.SetTextColor(107, 103, 94)
	p.label(57, 207, 10, fmt.Sprintf("Invoice Number:  %s    Rev. %d", r.Number, r.Version), false)
	p.label(57, 225, 10, "Invoice Date:  "+time.Unix(r.IssuedAt, 0).In(sg).Format("02 Jan 2006"), false)
	p.SetTextColor(232, 74, 31)
	p.label(538, 180, 13, status, true)
	p.SetTextColor(35, 34, 30)
	p.label(57, 267, 12, "Billed to", false)
	p.lines(289, 11, r.Name, 3)
	p.Line(57, 350, 538, 350)
	p.label(57, 377, 11, "Description", false)
	p.label(538, 377, 11, "Amount", true)
	p.Line(57, 392, 538, 392)
	p.label(57, 419, 11, "Account top-up — "+r.Credits+" credits", false)
	p.label(538, 419, 11, r.Currency+" "+r.Paid, true)
	y := 419.
	for _, item := range []struct {
		label, value string
		show         bool
	}{
		{"Refunded", r.Refunded, refunded.IsPositive()},
		{"Chargeback", r.ChargedBack, lost.IsPositive()},
		{"Under dispute (included in total)", r.Held, held.IsPositive()},
	} {
		if !item.show {
			continue
		}
		y += 24
		p.label(57, y, 10, item.label, false)
		p.label(538, y, 10, r.Currency+" "+item.value, true)
	}
	p.Line(57, y+18, 538, y+18)
	p.label(57, y+45, 12, "Total", false)
	p.label(538, y+45, 12, r.Currency+" "+net.StringFixed(-paid.Exponent()), true)
	p.label(57, 590, 12, "Payments", false)
	p.SetTextColor(107, 103, 94)
	p.label(57, 615, 10, strings.ToUpper(r.Method)+"    "+time.Unix(r.PaidAt, 0).In(sg).Format("02 Jan 2006 15:04 MST"), false)
	p.lines(637, 9, "Transaction reference:  "+r.Reference, 6)
	p.Line(57, 750, 538, 750)
	p.label(57, 776, 10, "Thank you.", false)
	if p.err != nil {
		return nil, p.err
	}
	return p.GetBytesPdfReturnErr()
}
