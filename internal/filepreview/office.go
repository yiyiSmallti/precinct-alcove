package filepreview

import (
	"archive/zip"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	maxTextBytes   = 2 << 20  // 2 MiB for text/code/markdown/json/csv
	maxXMLBytes    = 16 << 20 // 16 MiB cap per XML part inside Office archives
	maxCSVRows     = 2000
	maxXlsxRows    = 2000
	maxXlsxCols    = 100
	maxZipEntries  = 5000
	maxOfficeMedia = 20 << 20
)

// readLimited reads at most limit bytes from path and reports whether the file
// was truncated.
func readLimited(path string, limit int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

type tableData struct {
	Headers   []string
	Rows      [][]string
	Truncated bool
	TotalRows int
}

func parseCSVFile(p string, sep rune) (*tableData, error) {
	raw, truncated, err := readLimited(p, maxTextBytes)
	if err != nil {
		return nil, err
	}
	// Strip UTF-8 BOM if present.
	raw = []byte(strings.TrimPrefix(string(raw), "\ufeff"))
	r := csv.NewReader(strings.NewReader(string(raw)))
	r.Comma = sep
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	var all [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Still keep rows parsed so far if a truncated tail breaks quoting.
			if truncated && len(all) > 0 {
				break
			}
			return nil, err
		}
		all = append(all, rec)
		if len(all) > maxCSVRows {
			truncated = true
			break
		}
	}
	td := &tableData{Truncated: truncated}
	if len(all) == 0 {
		return td, nil
	}
	td.Headers = all[0]
	if len(all) > 1 {
		td.Rows = all[1:]
	}
	td.TotalRows = len(td.Rows)
	return td, nil
}

// --- ZIP archive listing ---

type zipEntryInfo struct {
	Name       string `json:"name"`
	Dir        bool   `json:"dir"`
	Size       uint64 `json:"size"`
	Compressed uint64 `json:"compressed"`
	ModTime    string `json:"modTime"`
}

func parseZipArchive(p string) ([]zipEntryInfo, bool, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, false, err
	}
	defer zr.Close()
	truncated := len(zr.File) > maxZipEntries
	limit := len(zr.File)
	if truncated {
		limit = maxZipEntries
	}
	items := make([]zipEntryInfo, 0, limit)
	for _, f := range zr.File[:limit] {
		items = append(items, zipEntryInfo{
			Name:       f.Name,
			Dir:        f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/"),
			Size:       f.UncompressedSize64,
			Compressed: f.CompressedSize64,
			ModTime:    f.Modified.Format("2006-01-02 15:04"),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})
	return items, truncated, nil
}

// --- DOCX ---

type docxBlock struct {
	Kind  string     // "heading", "p", "table", "image"
	Level int        // heading level 1-6
	Runs  []docxRun  // for heading/p
	Rows  [][]string // for table
	Media string     // relative media path inside docx, e.g. "media/image1.png"
}

type docxRun struct {
	Text   string
	Bold   bool
	Italic bool
}

func readZipFile(zr *zip.ReadCloser, name string) ([]byte, error) {
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxXMLBytes))
		}
	}
	return nil, os.ErrNotExist
}

func readOfficeMedia(docPath, mediaName string) ([]byte, string, error) {
	clean := path.Clean("/" + strings.ReplaceAll(mediaName, "\\", "/"))
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || strings.Contains(clean, "..") {
		return nil, "", os.ErrNotExist
	}
	zr, err := zip.OpenReader(docPath)
	if err != nil {
		return nil, "", err
	}
	defer zr.Close()
	candidates := []string{
		clean,
		"word/" + clean,
		"ppt/" + clean,
		"xl/" + clean,
	}
	for _, f := range zr.File {
		for _, c := range candidates {
			if f.Name == c {
				rc, err := f.Open()
				if err != nil {
					return nil, "", err
				}
				defer rc.Close()
				data, err := io.ReadAll(io.LimitReader(rc, maxOfficeMedia))
				if err != nil {
					return nil, "", err
				}
				return data, mimeType(filepath.Base(f.Name)), nil
			}
		}
	}
	return nil, "", os.ErrNotExist
}

func parseDocx(p string) ([]docxBlock, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	rels := map[string]string{}
	if relData, err := readZipFile(zr, "word/_rels/document.xml.rels"); err == nil {
		var r struct {
			Items []struct {
				ID     string `xml:"Id,attr"`
				Target string `xml:"Target,attr"`
			} `xml:"Relationship"`
		}
		if xml.Unmarshal(relData, &r) == nil {
			for _, it := range r.Items {
				rels[it.ID] = strings.TrimPrefix(path.Clean("/"+it.Target), "/")
			}
		}
	}

	docData, err := readZipFile(zr, "word/document.xml")
	if err != nil {
		return nil, fmt.Errorf("missing word/document.xml: %w", err)
	}

	dec := xml.NewDecoder(strings.NewReader(string(docData)))
	var blocks []docxBlock
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return blocks, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "p":
			bs := parseDocxParagraph(dec, rels)
			blocks = append(blocks, bs...)
		case "tbl":
			if tbl := parseDocxTable(dec); len(tbl.Rows) > 0 {
				blocks = append(blocks, tbl)
			}
		}
	}
	return blocks, nil
}

func parseDocxParagraph(dec *xml.Decoder, rels map[string]string) []docxBlock {
	var blocks []docxBlock
	var runs []docxRun
	headingLevel := 0
	inRun := false
	bold := false
	italic := false
	depth := 1

	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "pStyle":
				for _, a := range t.Attr {
					if a.Name.Local == "val" {
						v := strings.ToLower(a.Value)
						if strings.HasPrefix(v, "heading") || strings.HasPrefix(v, "title") {
							if strings.HasPrefix(v, "title") {
								headingLevel = 1
							} else if n, err := strconv.Atoi(strings.TrimPrefix(v, "heading")); err == nil && n >= 1 && n <= 6 {
								headingLevel = n
							} else {
								headingLevel = 2
							}
						}
					}
				}
			case "r":
				inRun, bold, italic = true, false, false
			case "b":
				if inRun {
					bold = !attrFalse(t.Attr)
				}
			case "i":
				if inRun {
					italic = !attrFalse(t.Attr)
				}
			case "br":
				runs = append(runs, docxRun{Text: "\n"})
			case "tab":
				runs = append(runs, docxRun{Text: "\t"})
			case "blip":
				for _, a := range t.Attr {
					if a.Name.Local == "embed" {
						if target := rels[a.Value]; target != "" {
							blocks = append(blocks, docxBlock{Kind: "image", Media: target})
						}
					}
				}
			case "t":
				var text string
				if err := dec.DecodeElement(&text, &t); err == nil && text != "" {
					runs = append(runs, docxRun{Text: text, Bold: bold, Italic: italic})
				}
				depth--
			}
		case xml.EndElement:
			depth--
			if t.Name.Local == "r" {
				inRun = false
			}
		}
	}

	var combined strings.Builder
	for _, r := range runs {
		combined.WriteString(r.Text)
	}
	if strings.TrimSpace(combined.String()) != "" {
		b := docxBlock{Kind: "p", Runs: runs}
		if headingLevel > 0 {
			b.Kind = "heading"
			b.Level = headingLevel
		}
		blocks = append([]docxBlock{b}, blocks...)
	}
	return blocks
}

func attrFalse(attrs []xml.Attr) bool {
	for _, a := range attrs {
		if a.Name.Local == "val" {
			v := strings.ToLower(a.Value)
			return v == "0" || v == "false" || v == "off"
		}
	}
	return false
}

func parseDocxTable(dec *xml.Decoder) docxBlock {
	var rows [][]string
	var curRow []string
	var curCell strings.Builder
	inCell := false
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "tr":
				curRow = nil
			case "tc":
				inCell = true
				curCell.Reset()
			case "p":
				if inCell && curCell.Len() > 0 {
					curCell.WriteString("\n")
				}
			case "t":
				var text string
				if err := dec.DecodeElement(&text, &t); err == nil && inCell {
					curCell.WriteString(text)
				}
				depth--
			}
		case xml.EndElement:
			depth--
			switch t.Name.Local {
			case "tc":
				if inCell {
					curRow = append(curRow, strings.TrimSpace(curCell.String()))
					inCell = false
				}
			case "tr":
				if len(curRow) > 0 {
					rows = append(rows, curRow)
				}
			}
		}
	}
	return docxBlock{Kind: "table", Rows: rows}
}

// --- XLSX ---

type xlsxSheet struct {
	Name      string     `json:"name"`
	Rows      [][]string `json:"rows"`
	Truncated bool       `json:"truncated"`
}

func parseXlsx(p string) ([]xlsxSheet, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	// Shared strings
	var shared []string
	if ssData, err := readZipFile(zr, "xl/sharedStrings.xml"); err == nil {
		shared = parseXlsxSharedStrings(ssData)
	}

	// Workbook sheet list + rels
	rels := map[string]string{}
	if relData, err := readZipFile(zr, "xl/_rels/workbook.xml.rels"); err == nil {
		var r struct {
			Items []struct {
				ID     string `xml:"Id,attr"`
				Target string `xml:"Target,attr"`
			} `xml:"Relationship"`
		}
		if xml.Unmarshal(relData, &r) == nil {
			for _, it := range r.Items {
				t := strings.TrimPrefix(it.Target, "/")
				if !strings.HasPrefix(t, "xl/") {
					t = "xl/" + t
				}
				rels[it.ID] = path.Clean(t)
			}
		}
	}

	type sheetRef struct {
		name   string
		target string
	}
	var refs []sheetRef
	if wbData, err := readZipFile(zr, "xl/workbook.xml"); err == nil {
		dec := xml.NewDecoder(strings.NewReader(string(wbData)))
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			se, ok := tok.(xml.StartElement)
			if !ok || se.Name.Local != "sheet" {
				continue
			}
			var name, rid string
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "name":
					name = a.Value
				case "id":
					rid = a.Value
				}
			}
			if target := rels[rid]; target != "" {
				refs = append(refs, sheetRef{name: name, target: target})
			}
		}
	}

	// Fallback if workbook.xml didn't map sheets
	if len(refs) == 0 {
		for _, f := range zr.File {
			if strings.HasPrefix(f.Name, "xl/worksheets/sheet") && strings.HasSuffix(f.Name, ".xml") {
				refs = append(refs, sheetRef{
					name:   strings.TrimSuffix(filepath.Base(f.Name), ".xml"),
					target: f.Name,
				})
			}
		}
		sort.Slice(refs, func(i, j int) bool { return refs[i].target < refs[j].target })
	}

	var sheets []xlsxSheet
	for _, ref := range refs {
		data, err := readZipFile(zr, ref.target)
		if err != nil {
			continue
		}
		rows, truncated := parseXlsxWorksheet(data, shared)
		sheets = append(sheets, xlsxSheet{
			Name:      ref.name,
			Rows:      rows,
			Truncated: truncated,
		})
	}
	return sheets, nil
}

func parseXlsxSharedStrings(data []byte) []string {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	var out []string
	inSI := false
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				buf.Reset()
			case "t":
				if inSI {
					var s string
					if dec.DecodeElement(&s, &t) == nil {
						buf.WriteString(s)
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "si" && inSI {
				out = append(out, buf.String())
				inSI = false
			}
		}
	}
	return out
}

func colIndexFromRef(ref string) int {
	col := 0
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		if c >= 'A' && c <= 'Z' {
			col = col*26 + int(c-'A'+1)
		} else if c >= 'a' && c <= 'z' {
			col = col*26 + int(c-'a'+1)
		} else {
			break
		}
	}
	return col - 1
}

func parseXlsxWorksheet(data []byte, shared []string) ([][]string, bool) {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	var rows [][]string
	var curRow []string
	var cellType string
	cellCol := -1
	inRow := false
	inCell := false
	truncated := false

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				if len(rows) >= maxXlsxRows {
					truncated = true
					return rows, true
				}
				inRow = true
				curRow = nil
			case "c":
				if !inRow {
					continue
				}
				inCell = true
				cellType = ""
				cellCol = len(curRow)
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "t":
						cellType = a.Value
					case "r":
						if idx := colIndexFromRef(a.Value); idx >= 0 {
							cellCol = idx
						}
					}
				}
			case "v":
				if inCell {
					var v string
					if dec.DecodeElement(&v, &t) == nil {
						val := v
						if cellType == "s" {
							if idx, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && idx >= 0 && idx < len(shared) {
								val = shared[idx]
							}
						} else if cellType == "b" {
							if v == "1" {
								val = "TRUE"
							} else {
								val = "FALSE"
							}
						}
						if cellCol >= 0 && cellCol < maxXlsxCols {
							for len(curRow) <= cellCol {
								curRow = append(curRow, "")
							}
							curRow[cellCol] = val
						}
					}
				}
			case "t":
				if inCell && cellType == "inlineStr" {
					var v string
					if dec.DecodeElement(&v, &t) == nil && cellCol >= 0 && cellCol < maxXlsxCols {
						for len(curRow) <= cellCol {
							curRow = append(curRow, "")
						}
						curRow[cellCol] += v
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "c":
				inCell = false
			case "row":
				if inRow {
					// Trim trailing empty cells
					for len(curRow) > 0 && curRow[len(curRow)-1] == "" {
						curRow = curRow[:len(curRow)-1]
					}
					if len(curRow) > 0 {
						rows = append(rows, curRow)
					}
					inRow = false
				}
			}
		}
	}
	return rows, truncated
}

// --- PPTX ---

type pptxSlide struct {
	Number     int      `json:"number"`
	Paragraphs []string `json:"paragraphs"`
}

func parsePptx(p string) ([]pptxSlide, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	type slideFile struct {
		num  int
		name string
	}
	var files []slideFile
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") {
			base := strings.TrimPrefix(strings.TrimSuffix(filepath.Base(f.Name), ".xml"), "slide")
			n, _ := strconv.Atoi(base)
			files = append(files, slideFile{num: n, name: f.Name})
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].num != files[j].num {
			return files[i].num < files[j].num
		}
		return files[i].name < files[j].name
	})

	var slides []pptxSlide
	for idx, sf := range files {
		data, err := readZipFile(zr, sf.name)
		if err != nil {
			continue
		}
		paras := parsePptxSlideText(data)
		num := sf.num
		if num == 0 {
			num = idx + 1
		}
		slides = append(slides, pptxSlide{Number: num, Paragraphs: paras})
	}
	return slides, nil
}

func parsePptxSlideText(data []byte) []string {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	var paras []string
	var cur strings.Builder
	inP := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				inP = true
				cur.Reset()
			case "t":
				if inP {
					var s string
					if dec.DecodeElement(&s, &t) == nil {
						cur.WriteString(s)
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "p" && inP {
				if text := strings.TrimSpace(cur.String()); text != "" {
					paras = append(paras, text)
				}
				inP = false
			}
		}
	}
	return paras
}
