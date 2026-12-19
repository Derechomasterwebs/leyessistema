package boe

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// ParsedVersion represents a single temporal redaction of an article.
type ParsedVersion struct {
	VigenteDesde     string // YYYY-MM-DD
	VigenteHasta     string // YYYY-MM-DD or "" if current
	IDNormaRedaccion string
	NotaMod          string
	Titulo           string
	Markdown         string
	HTML             string
	Hash             string
	EsActual         bool
}

// ParsedArticulo represents an extracted article with full hierarchy & history.
type ParsedArticulo struct {
	Slug            string
	Titulo          string
	Libro           string
	TituloNorma     string
	Capitulo        string
	Seccion         string
	NotaMod         string
	Derogado        bool
	ProximaVigencia string // YYYYMMDD
	MarkdownVigente string
	HTMLVigente     string
	HashVigente     string
	Versiones       []ParsedVersion // ordered newest -> oldest (index 0 = current)
}

// ParsedBloque groups articles by Title/Book/Chapter.
type ParsedBloque struct {
	Slug       string
	Nombre     string
	Libro      string
	RangoTexto string
	Articulos  []ParsedArticulo
}

// xmlNode is a lightweight DOM node for faithful BOE XML traversal.
type xmlNode struct {
	Local string
	Attrs map[string]string
	Text  string
	Tail  string
	Kids  []*xmlNode
}

func (n *xmlNode) attr(name string) string {
	return strings.TrimSpace(n.Attrs[name])
}

func parseXMLTree(data []byte) (*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []*xmlNode
	var root *xmlNode

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			attrs := make(map[string]string, len(t.Attr))
			for _, a := range t.Attr {
				attrs[a.Name.Local] = a.Value
			}
			node := &xmlNode{
				Local: strings.ToLower(t.Name.Local),
				Attrs: attrs,
			}
			if len(stack) == 0 {
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.Kids = append(parent.Kids, node)
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			top := stack[len(stack)-1]
			txt := string(t)
			if len(top.Kids) == 0 {
				top.Text += txt
			} else {
				top.Kids[len(top.Kids)-1].Tail += txt
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("empty xml document")
	}
	return root, nil
}

func (n *xmlNode) findPath(path ...string) *xmlNode {
	cur := n
	for _, p := range path {
		var next *xmlNode
		for _, k := range cur.Kids {
			if k.Local == p {
				next = k
				break
			}
		}
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

func (n *xmlNode) iter(fn func(*xmlNode)) {
	fn(n)
	for _, k := range n.Kids {
		k.iter(fn)
	}
}

func cleanNodeText(n *xmlNode) string {
	var parts []string
	var walk func(*xmlNode)
	walk = func(cur *xmlNode) {
		if cur.Local == "br" {
			parts = append(parts, " ")
		}
		if cur.Text != "" {
			parts = append(parts, cur.Text)
		}
		for _, k := range cur.Kids {
			walk(k)
			if k.Tail != "" {
				parts = append(parts, k.Tail)
			}
		}
	}
	walk(n)
	return strings.Join(strings.Fields(strings.Join(parts, "")), " ")
}

func tableNodeToMarkdown(table *xmlNode) string {
	var rows [][]string
	table.iter(func(n *xmlNode) {
		if n.Local != "tr" {
			return
		}
		var cells []string
		for _, k := range n.Kids {
			if k.Local == "th" || k.Local == "td" {
				cells = append(cells, cleanNodeText(k))
			}
		}
		if len(cells) > 0 {
			rows = append(rows, cells)
		}
	})
	return TablaAMarkdown(rows)
}

var (
	rxLibroClass   = regexp.MustCompile(`(?i)\blibro(?:_num|_tit)?\b`)
	rxTituloClass  = regexp.MustCompile(`(?i)\btitulo_num\b`)
	rxTituloTit    = regexp.MustCompile(`(?i)\btitulo_tit\b`)
	rxCapClass     = regexp.MustCompile(`(?i)\bcapitulo_num\b`)
	rxCapTit       = regexp.MustCompile(`(?i)\bcapitulo_tit\b`)
	rxSeccionClass = regexp.MustCompile(`(?i)\bseccion(?:_num|_tit)?\b`)
	rxArtClass     = regexp.MustCompile(`(?i)\barticulo\b`)
	rxHeadLibro    = regexp.MustCompile(`(?i)^LIBRO\b`)
	rxHeadTitulo   = regexp.MustCompile(`(?i)^T[ÍI]TULO\b`)
	rxHeadCap      = regexp.MustCompile(`(?i)^CAP[ÍI]TULO\b`)
	rxHeadSeccion  = regexp.MustCompile(`(?i)^SECCI[ÓO]N\b`)
)

type jerarquiaState struct {
	libro    string
	titulo   string
	capitulo string
	seccion  string
}

func (j *jerarquiaState) updateFromVersion(ver *xmlNode, fallback string) {
	var pElems []*xmlNode
	ver.iter(func(n *xmlNode) {
		if n.Local == "p" {
			pElems = append(pElems, n)
		}
	})
	collect := func(rx *regexp.Regexp) []string {
		var out []string
		for _, p := range pElems {
			if rx.MatchString(p.attr("class")) {
				if t := cleanNodeText(p); t != "" {
					out = append(out, t)
				}
			}
		}
		return out
	}

	updated := false
	if xs := collect(rxLibroClass); len(xs) > 0 {
		j.libro = strings.Join(xs, " — ")
		j.titulo, j.capitulo, j.seccion = "", "", ""
		updated = true
	}
	if xs := append(collect(rxTituloClass), collect(rxTituloTit)...); len(xs) > 0 {
		j.titulo = strings.Join(xs, " — ")
		j.capitulo, j.seccion = "", ""
		updated = true
	}
	if xs := append(collect(rxCapClass), collect(rxCapTit)...); len(xs) > 0 {
		j.capitulo = strings.Join(xs, " — ")
		j.seccion = ""
		updated = true
	}
	if xs := collect(rxSeccionClass); len(xs) > 0 {
		j.seccion = strings.Join(xs, " — ")
		updated = true
	}

	if !updated {
		var texts []string
		for _, p := range pElems {
			if t := cleanNodeText(p); t != "" {
				texts = append(texts, t)
			}
		}
		txt := strings.Join(texts, " — ")
		if txt == "" {
			txt = strings.TrimSpace(fallback)
		}
		switch {
		case rxHeadLibro.MatchString(txt):
			j.libro = txt
			j.titulo, j.capitulo, j.seccion = "", "", ""
		case rxHeadTitulo.MatchString(txt):
			j.titulo = txt
			j.capitulo, j.seccion = "", ""
		case rxHeadCap.MatchString(txt):
			j.capitulo = txt
			j.seccion = ""
		case rxHeadSeccion.MatchString(txt):
			j.seccion = txt
		}
	}
}

func extractNotaMod(ver *xmlNode) string {
	var notas []string
	for _, ch := range ver.Kids {
		if ch.Local != "blockquote" {
			continue
		}
		foundP := false
		ch.iter(func(n *xmlNode) {
			if n.Local == "p" {
				if t := cleanNodeText(n); t != "" {
					notas = append(notas, t)
					foundP = true
				}
			}
		})
		if !foundP {
			if t := cleanNodeText(ch); t != "" {
				notas = append(notas, t)
			}
		}
	}
	for _, nota := range notas {
		low := strings.ToLower(nota)
		for _, kw := range PalabrasNotaMod {
			if strings.Contains(low, kw) {
				return nota
			}
		}
	}
	if len(notas) > 0 {
		return notas[0]
	}
	idNorma := ver.attr("id_norma")
	fVig := ver.attr("fecha_vigencia")
	if idNorma != "" && len(fVig) == 8 {
		return fmt.Sprintf("Ref. %s (vigencia %s)", idNorma, FormatDateISO(fVig))
	}
	return ""
}

func renderVersionXML(ver *xmlNode, fallbackTitle string) (titulo, cuerpo, notaMod string) {
	var tituloEl *xmlNode
	for _, ch := range ver.Kids {
		if ch.Local == "p" && rxArtClass.MatchString(ch.attr("class")) {
			tituloEl = ch
			break
		}
	}
	if tituloEl != nil {
		titulo = cleanNodeText(tituloEl)
	} else {
		titulo = strings.TrimSpace(fallbackTitle)
	}
	if !RxArticuloInicio.MatchString(titulo) {
		return "", "", ""
	}
	notaMod = extractNotaMod(ver)

	var parrafos []string
	for _, ch := range ver.Kids {
		if ch == tituloEl {
			continue
		}
		switch ch.Local {
		case "blockquote":
			continue
		case "table":
			if mdT := tableNodeToMarkdown(ch); mdT != "" {
				parrafos = append(parrafos, mdT, "")
			}
		case "ul", "ol":
			ch.iter(func(n *xmlNode) {
				if n.Local == "li" {
					if t := cleanNodeText(n); t != "" {
						parrafos = append(parrafos, "- "+t)
					}
				}
			})
			parrafos = append(parrafos, "")
		case "p":
			cls := strings.Fields(strings.ToLower(ch.attr("class")))
			skip := false
			for _, c := range cls {
				if c == "pie_unico" || c == "nota" || c == "nota_pie" || c == "linksubir" {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			if t := cleanNodeText(ch); t != "" {
				parrafos = append(parrafos, t, "")
			}
		}
	}
	cuerpo = strings.TrimSpace(strings.Join(parrafos, "\n"))
	if cuerpo == "" && RxDerogado.MatchString(titulo) {
		cuerpo = DefaultDerogadoText(titulo)
	}
	return titulo, cuerpo, notaMod
}

type versionEntry struct {
	key  string
	idx  int
	node *xmlNode
}

// ParseNormaXMLComplete parses the BOE consolidated XML response, preserving
// current versions, future vacatio legis alerts, historical redactions and
// expired blocks (same semantics as scripts/boe_core.py).
func ParseNormaXMLComplete(xmlBytes []byte, hoyAAAAMMDD string) ([]ParsedArticulo, string, error) {
	root, err := parseXMLTree(xmlBytes)
	if err != nil {
		return nil, "", fmt.Errorf("parse xml: %w", err)
	}
	if statusCode := root.findPath("status", "code"); statusCode != nil {
		if code := strings.TrimSpace(cleanNodeText(statusCode)); code != "" && code != "200" {
			return nil, "", fmt.Errorf("API BOE devolvió status %s", code)
		}
	}
	textoNode := root.findPath("data", "texto")
	if textoNode == nil {
		return nil, "", nil
	}

	var articulos []ParsedArticulo
	histCaducados := map[string][]ParsedVersion{}
	hashesCad := map[string]map[string]bool{}
	proximaVigenciaLey := ""
	var jer jerarquiaState

	for _, bloque := range textoNode.Kids {
		if bloque.Local != "bloque" {
			continue
		}
		tipo := strings.ToLower(bloque.attr("tipo"))
		titAttr := strings.Join(strings.Fields(bloque.attr("titulo")), " ")
		fechaCad := bloque.attr("fecha_caducidad")

		if len(fechaCad) == 8 && isAllDigits(fechaCad) && fechaCad <= hoyAAAAMMDD {
			if tipo == "precepto" || tipo == "parte_dispositiva" || tipo == "" {
				var versCad []versionEntry
				for idx, ch := range bloque.Kids {
					if ch.Local == "version" {
						k := ch.attr("fecha_vigencia")
						if k == "" {
							k = ch.attr("fecha_publicacion")
						}
						versCad = append(versCad, versionEntry{key: k, idx: idx, node: ch})
					}
				}
				sort.Slice(versCad, func(i, j int) bool {
					if versCad[i].key != versCad[j].key {
						return versCad[i].key < versCad[j].key
					}
					return versCad[i].idx < versCad[j].idx
				})
				for i := len(versCad) - 1; i >= 0; i-- {
					fIni := versCad[i].key
					fFin := fechaCad
					if i+1 < len(versCad) {
						fFin = versCad[i+1].key
					}
					titAnt, cuerpoAnt, notaAnt := renderVersionXML(versCad[i].node, titAttr)
					if titAnt == "" || cuerpoAnt == "" {
						continue
					}
					if IsDerogadoText(titAnt, cuerpoAnt) && len(cuerpoAnt) <= 40 {
						continue
					}
					slugCad := SlugArticulo(titAnt)
					mdAnt := strings.TrimSpace("# " + titAnt + "\n\n" + cuerpoAnt)
					hAnt := HashText(mdAnt)
					if hashesCad[slugCad] == nil {
						hashesCad[slugCad] = map[string]bool{}
					}
					if hashesCad[slugCad][hAnt] {
						continue
					}
					hashesCad[slugCad][hAnt] = true
					histCaducados[slugCad] = append(histCaducados[slugCad], ParsedVersion{
						VigenteDesde:     FormatDateISO(fIni),
						VigenteHasta:     FormatDateISO(fFin),
						IDNormaRedaccion: versCad[i].node.attr("id_norma"),
						NotaMod:          notaAnt,
						Titulo:           titAnt,
						Markdown:         mdAnt,
						HTML:             RenderMarkdownToHTML(mdAnt),
						Hash:             hAnt,
						EsActual:         false,
					})
				}
			}
			continue
		}

		var versiones []*xmlNode
		for _, ch := range bloque.Kids {
			if ch.Local == "version" {
				versiones = append(versiones, ch)
			}
		}
		if len(versiones) == 0 {
			continue
		}

		var vigentes []versionEntry
		var futuras []versionEntry
		for idx, ver := range versiones {
			fVig := ver.attr("fecha_vigencia")
			fPub := ver.attr("fecha_publicacion")
			if len(fVig) == 8 && isAllDigits(fVig) && fVig > hoyAAAAMMDD {
				futuras = append(futuras, versionEntry{key: fVig, idx: idx, node: ver})
			} else {
				k := fVig
				if k == "" {
					k = fPub
				}
				vigentes = append(vigentes, versionEntry{key: k, idx: idx, node: ver})
			}
		}

		proxBloque := ""
		for _, f := range futuras {
			if proxBloque == "" || f.key < proxBloque {
				proxBloque = f.key
			}
		}
		if proxBloque != "" && (proximaVigenciaLey == "" || proxBloque < proximaVigenciaLey) {
			proximaVigenciaLey = proxBloque
		}

		var verActual *xmlNode
		var fActualDesde string
		var pasadas []versionEntry
		if len(vigentes) > 0 {
			sort.Slice(vigentes, func(i, j int) bool {
				if vigentes[i].key != vigentes[j].key {
					return vigentes[i].key < vigentes[j].key
				}
				return vigentes[i].idx < vigentes[j].idx
			})
			last := vigentes[len(vigentes)-1]
			verActual = last.node
			fActualDesde = last.key
			pasadas = vigentes[:len(vigentes)-1]
		} else {
			sort.Slice(futuras, func(i, j int) bool {
				if futuras[i].key != futuras[j].key {
					return futuras[i].key < futuras[j].key
				}
				return futuras[i].idx < futuras[j].idx
			})
			verActual = futuras[0].node
			fActualDesde = futuras[0].key
		}

		if tipo == "encabezado" {
			jer.updateFromVersion(verActual, titAttr)
			continue
		}
		if tipo != "precepto" && tipo != "parte_dispositiva" && tipo != "" {
			continue
		}

		titulo, cuerpo, notaMod := renderVersionXML(verActual, titAttr)
		if titulo == "" || cuerpo == "" {
			continue
		}

		mdVigente := strings.TrimSpace("# " + titulo + "\n\n" + cuerpo)
		htmlVigente := RenderMarkdownToHTML(mdVigente)
		hashVigente := HashText(mdVigente)

		versionesList := []ParsedVersion{{
			VigenteDesde:     FormatDateISO(fActualDesde),
			VigenteHasta:     "",
			IDNormaRedaccion: verActual.attr("id_norma"),
			NotaMod:          notaMod,
			Titulo:           titulo,
			Markdown:         mdVigente,
			HTML:             htmlVigente,
			Hash:             hashVigente,
			EsActual:         true,
		}}
		seenHashes := map[string]bool{hashVigente: true}

		for i := len(pasadas) - 1; i >= 0; i-- {
			fIni := pasadas[i].key
			fFin := vigentes[i+1].key
			titAnt, cuerpoAnt, notaAnt := renderVersionXML(pasadas[i].node, titAttr)
			if titAnt == "" || cuerpoAnt == "" {
				continue
			}
			mdAnt := strings.TrimSpace("# " + titAnt + "\n\n" + cuerpoAnt)
			hAnt := HashText(mdAnt)
			if seenHashes[hAnt] {
				continue
			}
			seenHashes[hAnt] = true
			versionesList = append(versionesList, ParsedVersion{
				VigenteDesde:     FormatDateISO(fIni),
				VigenteHasta:     FormatDateISO(fFin),
				IDNormaRedaccion: pasadas[i].node.attr("id_norma"),
				NotaMod:          notaAnt,
				Titulo:           titAnt,
				Markdown:         mdAnt,
				HTML:             RenderMarkdownToHTML(mdAnt),
				Hash:             hAnt,
				EsActual:         false,
			})
		}

		derogado := IsDerogadoText(titulo, cuerpo)
		if nums := ExtraerNumerosAgrupados(titulo); len(nums) > 0 {
			for _, num := range nums {
				titInd := fmt.Sprintf("Artículo %d.", num)
				mdInd := strings.TrimSpace("# " + titInd + "\n\n" + cuerpo)
				versCopy := make([]ParsedVersion, len(versionesList))
				copy(versCopy, versionesList)
				versCopy[0].Titulo = titInd
				versCopy[0].Markdown = mdInd
				versCopy[0].HTML = RenderMarkdownToHTML(mdInd)
				versCopy[0].Hash = HashText(mdInd)
				articulos = append(articulos, ParsedArticulo{
					Slug:            fmt.Sprintf("art-%d", num),
					Titulo:          titInd,
					Libro:           jer.libro,
					TituloNorma:     jer.titulo,
					Capitulo:        jer.capitulo,
					Seccion:         jer.seccion,
					NotaMod:         notaMod,
					Derogado:        derogado,
					ProximaVigencia: proxBloque,
					MarkdownVigente: mdInd,
					HTMLVigente:     versCopy[0].HTML,
					HashVigente:     versCopy[0].Hash,
					Versiones:       versCopy,
				})
			}
		} else {
			articulos = append(articulos, ParsedArticulo{
				Slug:            SlugArticulo(titulo),
				Titulo:          titulo,
				Libro:           jer.libro,
				TituloNorma:     jer.titulo,
				Capitulo:        jer.capitulo,
				Seccion:         jer.seccion,
				NotaMod:         notaMod,
				Derogado:        derogado,
				ProximaVigencia: proxBloque,
				MarkdownVigente: mdVigente,
				HTMLVigente:     htmlVigente,
				HashVigente:     hashVigente,
				Versiones:       versionesList,
			})
		}
	}

	// Merge expired historical blocks when matching article slug exists.
	if len(histCaducados) > 0 {
		for i := range articulos {
			extras := histCaducados[articulos[i].Slug]
			if len(extras) == 0 {
				continue
			}
			seen := map[string]bool{}
			for _, v := range articulos[i].Versiones {
				seen[v.Hash] = true
			}
			for _, ex := range extras {
				if !seen[ex.Hash] {
					articulos[i].Versiones = append(articulos[i].Versiones, ex)
					seen[ex.Hash] = true
				}
			}
		}
	}

	// Deduplicate colliding slugs
	vistos := map[string]int{}
	for i := range articulos {
		base := articulos[i].Slug
		if c, ok := vistos[base]; ok {
			vistos[base] = c + 1
			articulos[i].Slug = fmt.Sprintf("%s-%d", base, c+1)
		} else {
			vistos[base] = 1
		}
	}

	return articulos, proximaVigenciaLey, nil
}

// AgruparEnBloques groups articles into logical Title/Book/Chapter blocks
// matching scripts/boe_core.py and app.js.
func AgruparEnBloques(articulos []ParsedArticulo) []ParsedBloque {
	tieneTitulos := false
	tieneLibros := false
	tieneCapitulos := false
	for _, a := range articulos {
		if a.TituloNorma != "" {
			tieneTitulos = true
		}
		if a.Libro != "" {
			tieneLibros = true
		}
		if a.Capitulo != "" {
			tieneCapitulos = true
		}
	}

	var grupos []ParsedBloque
	idxMap := map[string]int{}

	for _, a := range articulos {
		etiqueta := "Articulado"
		if tieneTitulos {
			if a.TituloNorma != "" {
				etiqueta = a.TituloNorma
			} else if a.Libro != "" {
				etiqueta = a.Libro
			} else {
				etiqueta = "Disposiciones preliminares / finales"
			}
		} else if tieneLibros {
			if a.Libro != "" {
				etiqueta = a.Libro
			} else {
				etiqueta = "Disposiciones generales"
			}
		} else if tieneCapitulos {
			if a.Capitulo != "" {
				etiqueta = a.Capitulo
			} else {
				etiqueta = "Disposiciones generales"
			}
		}

		idx, ok := idxMap[etiqueta]
		if !ok {
			idx = len(grupos)
			libro := ""
			if tieneTitulos && tieneLibros && a.Libro != "" && a.Libro != etiqueta {
				libro = a.Libro
			}
			grupos = append(grupos, ParsedBloque{
				Slug:   fmt.Sprintf("title%d", idx+1),
				Nombre: etiqueta,
				Libro:  libro,
			})
			idxMap[etiqueta] = idx
		}
		if grupos[idx].Libro == "" && tieneTitulos && tieneLibros && a.Libro != "" && a.Libro != etiqueta {
			grupos[idx].Libro = a.Libro
		}
		grupos[idx].Articulos = append(grupos[idx].Articulos, a)
	}

	for i := range grupos {
		slugs := make([]string, len(grupos[i].Articulos))
		for j, a := range grupos[i].Articulos {
			slugs[j] = a.Slug
		}
		grupos[i].RangoTexto = ResumirRangoArticulos(slugs)
	}
	return grupos
}
