package reloj

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RutaInforme es el HTML que una persona abre para ver gates, la nota del
// revisor y la captura de cada criterio antes de aprobar el PR.
const RutaInforme = ".caja/informe.html"

// DirEvidencia es donde el e2e deja capturas y respuestas. No se commitea.
const DirEvidencia = ".caja/evidencia"

// chequearEvidenciaInforme exige, con la regla informe, un archivo por AC en
// .caja/evidencia. Si el journey toca pantalla, el archivo tiene que ser una
// captura o un video: un JSON no alcanza para aprobar una UI que nadie vio.
func chequearEvidenciaInforme(w WI) (string, string) {
	if w.Plan == nil || len(w.Plan.Journeys) == 0 {
		return "informe_sin_plan", "the informe rule requires a validated plan, with one journey per criterion"
	}
	archivos, err := listarEvidencia(w.Worktree)
	if err != nil {
		return "informe_sin_evidencia", "could not read " + DirEvidencia
	}
	var faltan []string
	for _, j := range w.Plan.Journeys {
		k := ClaveAC(j.Titulo)
		if k == "" {
			faltan = append(faltan, "journey without AC")
			continue
		}
		hits := deEsteAC(archivos, k)
		if len(hits) == 0 {
			faltan = append(faltan, k)
			continue
		}
		if superficieUI(j) && !tieneVisual(hits) {
			faltan = append(faltan, k+":no-screenshot")
		}
	}
	if len(faltan) > 0 {
		return "informe_sin_evidencia", strings.Join(faltan, ", ") + ": missing file in " + DirEvidencia + " (a screenshot if the journey touches a screen)"
	}
	return "", ""
}

func superficieUI(j Journey) bool {
	if strings.EqualFold(j.Clase, "carga") {
		return false
	}
	for _, s := range j.Stack {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "front", "web", "ui", "browser", "pantalla", "cliente":
			return true
		}
	}
	return false
}

// listarEvidencia recorre .caja/evidencia sin seguir enlaces: un enlace (archivo o carpeta)
// no es evidencia, y seguirlo metería en el informe un archivo del host.
func listarEvidencia(worktree string) ([]string, error) {
	r, err := abrirRaiz(worktree)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer r.Cerrar()
	var out []string
	var andar func(rel string, nivel int) error
	andar = func(rel string, nivel int) error {
		ents, err := r.Listar(filepath.Join(DirEvidencia, rel))
		if err != nil {
			if nivel == 0 {
				return nil // no hay carpeta de evidencia (o es un enlace)
			}
			return nil
		}
		for _, e := range ents {
			hijo := filepath.Join(rel, e.Name())
			switch {
			case e.Type().IsDir() && nivel < 8:
				if err := andar(hijo, nivel+1); err != nil {
					return err
				}
			case e.Type().IsRegular():
				out = append(out, filepath.ToSlash(hijo))
			}
		}
		return nil
	}
	if err := andar("", 0); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// deEsteAC acepta AC1-alta.png y rechaza AC10-alta.png cuando la clave es AC1.
func deEsteAC(archivos []string, clave string) []string {
	var out []string
	pref := strings.ToUpper(clave)
	for _, a := range archivos {
		base := strings.ToUpper(filepath.Base(a))
		if !strings.HasPrefix(base, pref) || len(base) == len(pref) {
			continue
		}
		switch base[len(pref)] {
		case '-', '_', '.', ' ':
			out = append(out, a)
		}
	}
	return out
}

func tieneVisual(archivos []string) bool {
	for _, a := range archivos {
		switch strings.ToLower(filepath.Ext(a)) {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".webm", ".mp4":
			return true
		}
	}
	return false
}

// cssInforme es un tablero de una pantalla: riel de PRs, captura, ficha.
// La página no scrollea. Si sobra texto, scrollea la zona.
const cssInforme = `
:root {
  --porcelain:#E4E9F0; --surface:#fff; --ink:#0E1A2D; --ink-soft:#586577;
  --azure:#2B66E0; --ember:#EE8A2B; --ok:#1B7A45; --mal:#A33B32;
  --line:rgba(14,26,45,.10); --stage:#070d18;
  --display:"Bricolage Grotesque","Avenir Next","Segoe UI",sans-serif;
  --body:"Hanken Grotesk","Avenir Next","Segoe UI",sans-serif;
  --mono:"Spline Sans Mono",ui-monospace,"SF Mono",monospace;
}
* { box-sizing:border-box; }
html, body { height:100%; margin:0; overflow:hidden; background:var(--porcelain); color:var(--ink); }
body { font:440 15px/1.4 var(--body); }
.app {
  height:100vh; min-width:1080px;
  display:grid;
  grid-template-columns:300px minmax(0,1fr) 360px;
  grid-template-rows:56px minmax(0,1fr);
  grid-template-areas:"bar bar bar" "riel escenario ficha";
}
.app h1, .app h2, .app p { margin:0; }
.sel { position:absolute; width:1px; height:1px; opacity:0; pointer-events:none; }
.bar {
  grid-area:bar; display:flex; align-items:center; gap:16px;
  padding:0 18px; background:var(--surface); border-bottom:1px solid var(--line);
}
.marca {
  font-family:var(--mono); font-size:11px; font-weight:560; letter-spacing:.18em;
  text-transform:uppercase; color:var(--azure); padding-right:14px; border-right:1px solid var(--line);
}
.bar h1 {
  flex:1; min-width:0; font-family:var(--display); font-weight:720; font-size:1.35rem;
  letter-spacing:-.035em; white-space:nowrap; overflow:hidden; text-overflow:ellipsis;
}
.pill {
  font-family:var(--mono); font-size:11px; letter-spacing:.12em; text-transform:uppercase;
  color:var(--ink-soft); background:var(--porcelain); border-radius:999px; padding:5px 10px; white-space:nowrap;
}
.pill.novota { color:var(--azure); background:rgba(43,102,224,.10); }
.riel {
  grid-area:riel; overflow:auto; padding:14px 12px 18px;
  display:flex; flex-direction:column; gap:12px;
  background:var(--porcelain); border-right:1px solid var(--line);
}
.pr {
  margin:0; background:var(--surface); border:1px solid var(--line);
  border-left:4px solid var(--tono, var(--azure)); border-radius:10px; padding:10px 8px 8px;
}
.prcab {
  display:flex; justify-content:space-between; align-items:center; padding:0 8px;
  font-family:var(--mono); font-size:11px; font-weight:560; letter-spacing:.12em;
  text-transform:uppercase; color:var(--tono, var(--azure));
}
.prname {
  padding:2px 8px 8px; font-family:var(--display); font-weight:640; font-size:16px;
  letter-spacing:-.02em; line-height:1.2; color:var(--ink);
}
.este {
  font-style:normal; letter-spacing:.08em; background:var(--tono, var(--azure));
  color:#fff; border-radius:999px; padding:2px 7px; font-size:10px;
}
label.fila {
  display:grid; grid-template-columns:64px minmax(0,1fr); gap:10px; align-items:center;
  margin:2px 0 0; padding:6px 8px; cursor:pointer; border-radius:8px;
}
label.fila:hover { background:rgba(14,26,45,.04); }
label.fila img, label.fila .hueco {
  width:64px; height:42px; object-fit:cover; object-position:top left;
  background:var(--stage); border-radius:4px; box-shadow:inset 0 0 0 1px rgba(14,26,45,.18);
}
label.fila .hueco { display:block; }
.accode {
  display:block; font-family:var(--mono); font-size:10px; font-weight:560;
  letter-spacing:.14em; text-transform:uppercase; color:var(--tono, var(--azure));
}
.actexto {
  display:block; font-size:13px; color:var(--ink);
  white-space:nowrap; overflow:hidden; text-overflow:ellipsis;
}
.escenario { grid-area:escenario; position:relative; background:var(--stage); min-width:0; min-height:0; }
.ficha { grid-area:ficha; position:relative; min-width:0; min-height:0; background:var(--surface); border-left:1px solid var(--line); }
.para { display:none; position:absolute; inset:0; min-width:0; min-height:0; }
.telon {
  flex:0 0 44px; display:flex; align-items:center; justify-content:space-between; gap:12px;
  padding:0 18px; background:#101a2c; color:#9aabbf;
  border-bottom:1px solid rgba(255,255,255,.06); border-left:4px solid var(--tono, var(--azure));
  font-family:var(--mono); font-size:11px; letter-spacing:.14em; text-transform:uppercase;
}
.telon .quien {
  font-family:var(--display); font-weight:640; font-size:15px; letter-spacing:-.02em;
  text-transform:none; color:#f4f7fb;
}
.telon .n { color:var(--tono, var(--azure)); margin-right:8px; font-family:var(--mono); font-size:11px; letter-spacing:.12em; }
.marco { flex:1; min-height:0; display:flex; overflow-x:auto; scroll-snap-type:x mandatory; }
.marco figure {
  flex:0 0 100%; margin:0; scroll-snap-align:center; min-width:0; min-height:0;
  display:flex; flex-direction:column; align-items:center; justify-content:center; padding:22px 28px 16px;
}
.marco img, .marco video {
  max-width:100%; max-height:calc(100% - 22px); object-fit:contain; background:#fff;
  box-shadow:0 18px 50px rgba(0,0,0,.45), 0 0 0 1px rgba(255,255,255,.08);
}
.vacio {
  flex:1; display:grid; place-items:center; color:#8A98AB;
  font-family:var(--mono); letter-spacing:.16em; text-transform:uppercase; font-size:12px;
}
figcaption {
  margin-top:10px; color:#9aabbf; font-family:var(--mono); font-size:10px;
  letter-spacing:.12em; text-transform:uppercase;
}
figcaption em { font-style:normal; color:var(--ember); letter-spacing:.02em; text-transform:none; font-family:var(--body); font-size:13px; }
.ficha .para { flex-direction:column; border-top:4px solid var(--tono, var(--azure)); }
.ficha .cuerpo { flex:1; min-height:0; overflow:auto; padding:18px 20px 12px; display:flex; flex-direction:column; gap:12px; }
.ficha .k { font-family:var(--mono); font-size:11px; letter-spacing:.16em; text-transform:uppercase; color:var(--tono, var(--azure)); }
.ficha h2 { font-family:var(--display); font-weight:720; font-size:1.55rem; letter-spacing:-.03em; line-height:1.12; }
.meta { color:var(--ink-soft); font-size:14px; }
.sellos { display:flex; flex-wrap:wrap; gap:6px; }
.sellos span {
  font-family:var(--mono); font-size:10px; letter-spacing:.12em; text-transform:uppercase;
  border-radius:999px; padding:4px 8px; color:var(--ink-soft); background:var(--porcelain);
}
.sellos .si { color:var(--ok); background:rgba(27,122,69,.10); }
.sellos .no { color:var(--mal); background:rgba(163,59,50,.10); }
blockquote { margin:0; padding:12px 14px; background:#fff7f0; border-left:3px solid var(--ember); border-radius:0 8px 8px 0; }
blockquote p { font-family:var(--display); font-weight:560; font-size:1.15rem; letter-spacing:-.02em; line-height:1.3; }
blockquote footer { margin-top:8px; color:var(--ink-soft); font-family:var(--mono); font-size:10px; letter-spacing:.12em; text-transform:uppercase; }
.sinnota { color:var(--ink-soft); font-family:var(--mono); font-size:11px; letter-spacing:.08em; text-transform:uppercase; }
.gates { display:flex; flex-wrap:wrap; gap:6px; margin:0; padding:0; list-style:none; }
.gates li {
  border:1px solid var(--line); border-radius:8px; padding:6px 8px; background:var(--porcelain);
  font-family:var(--mono); font-size:12px; display:flex; gap:8px;
}
.gates b { font-weight:560; }
.gates .ok b { color:var(--ok); }
.gates .mal b { color:var(--mal); }
details { border-top:1px solid var(--line); }
details summary { cursor:pointer; padding:8px 0; color:var(--ink-soft); font-family:var(--mono); font-size:10px; letter-spacing:.12em; text-transform:uppercase; }
pre {
  margin:0 0 8px; padding:10px 12px; overflow:auto; max-height:9rem; border-radius:8px;
  background:#f4f7fb; color:var(--ink); font:12px/1.45 var(--mono); white-space:pre-wrap;
}
.legal { flex:0 0 auto; margin:0; padding:12px 20px; border-top:1px solid var(--line); color:var(--ink-soft); font-size:13px; background:var(--surface); }
@media (prefers-color-scheme:dark) {
  :root {
    --porcelain:#0A1322; --surface:#121c2e; --ink:#E7ECF3; --ink-soft:#8A98AB;
    --line:rgba(231,236,243,.12); --stage:#050910;
  }
  label.fila:hover { background:rgba(231,236,243,.05); }
  pre, .gates li, .pill { background:#0c1524; }
  blockquote { background:#2a1c12; }
}
`

// escribirInformeHTML arma el tablero. Con el mismo feature en varios WI, cada
// uno queda en el riel con su evidencia. El HTML de cada worktree se escribe
// con rutas relativas a ese archivo.
func escribirInformeHTML(st Store, w WI, inf Informe) (string, error) {
	piezas := piezasDelInforme(st, w, inf)
	visto := map[string]bool{}
	var falloActual error
	escribioActual := false
	for _, p := range piezas {
		if p.w.Worktree == "" || visto[p.w.Worktree] {
			continue
		}
		visto[p.w.Worktree] = true
		err := volcarInforme(p.w, piezas)
		if p.w.ID == w.ID {
			escribioActual = true
			falloActual = err
		}
	}
	if !escribioActual {
		falloActual = volcarInforme(w, piezas)
	}
	if falloActual != nil {
		return "", falloActual
	}
	return RutaInforme, nil
}

func volcarInforme(ancla WI, piezas []piezaInforme) error {
	// .caja la escribe la caja: si es (o tiene) un enlace, el informe no sale por ahí.
	return escribirConfinado(ancla.Worktree, RutaInforme, []byte(renderTablero(ancla, piezas)), 0o644)
}

type piezaInforme struct {
	w     WI
	gates []GateInforme
	final map[string]string
}

type vistaArch struct {
	nombre, src, aviso, srcAbs string
}

type vistaAC struct {
	id, tono, ac, texto, meta string
	rojo, verde               string
	rojoSi, verdeSi           bool
	visual, otros             []vistaArch
	wi                        string
	pr                        int
}

func piezasDelInforme(st Store, w WI, inf Informe) []piezaInforme {
	ws := []WI{w}
	if strings.TrimSpace(w.Feature) != "" && st.Dir != "" {
		if todos, err := st.Lista(); err == nil {
			ws = nil
			for _, o := range todos {
				if o.Feature == w.Feature && !o.Quemada && o.Worktree != "" {
					if o.ID == w.ID {
						o = w
					}
					ws = append(ws, o)
				}
			}
			hay := false
			for _, o := range ws {
				if o.ID == w.ID {
					hay = true
				}
			}
			if !hay {
				ws = append(ws, w)
			}
			sort.Slice(ws, func(i, j int) bool {
				if ws[i].Orden != ws[j].Orden {
					if ws[i].Orden == 0 {
						return false
					}
					if ws[j].Orden == 0 {
						return true
					}
					return ws[i].Orden < ws[j].Orden
				}
				return ws[i].ID < ws[j].ID
			})
		}
	}
	out := make([]piezaInforme, len(ws))
	for i, o := range ws {
		p := piezaInforme{w: o, final: map[string]string{}}
		if o.ID == w.ID {
			p.gates = inf.Gates
			p.final = estadoPorAC(resultadosDe(inf.E2ERuta))
		} else if o.Corrida != nil {
			for _, g := range o.Corrida.Gates {
				p.gates = append(p.gates, GateInforme{Nombre: g.Nombre, Exit: g.Exit})
			}
			if o.E2E != "" {
				p.final = estadoPorAC(resultadosDe(filepath.Join(o.Worktree, o.E2E)))
			}
		}
		if p.final == nil {
			p.final = map[string]string{}
		}
		out[i] = p
	}
	return out
}

func renderTablero(ancla WI, piezas []piezaInforme) string {
	vistas := armarVistas(ancla, piezas)
	elegida := vistas[0].id
	for _, v := range vistas {
		if v.wi == ancla.ID {
			elegida = v.id
			break
		}
	}
	var b strings.Builder
	titulo := tituloInforme(ancla)
	if strings.TrimSpace(ancla.Feature) != "" && len(piezas) > 1 {
		titulo = ancla.Feature
	}
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">")
	fmt.Fprintf(&b, "<title>%s</title>", html.EscapeString(titulo))
	b.WriteString("<link rel=\"preconnect\" href=\"https://fonts.googleapis.com\">")
	b.WriteString("<link rel=\"stylesheet\" href=\"https://fonts.googleapis.com/css2?family=Bricolage+Grotesque:opsz,wght@12..96,560;12..96,720&family=Hanken+Grotesk:wght@440;560&family=Spline+Sans+Mono:wght@420;560&display=swap\">")
	b.WriteString("<style>")
	b.WriteString(cssInforme)
	for _, v := range vistas {
		fmt.Fprintf(&b, "#%s:checked ~ .app .para-%s{display:flex;flex-direction:column}", v.id, v.id)
		fmt.Fprintf(&b, "#%s:checked ~ .app label[for=%s]{background:color-mix(in srgb,%s 16%%,transparent);box-shadow:inset 3px 0 0 %s}", v.id, v.id, v.tono, v.tono)
	}
	b.WriteString("</style></head><body>")
	for _, v := range vistas {
		checked := ""
		if v.id == elegida {
			checked = " checked"
		}
		fmt.Fprintf(&b, "<input class=\"sel\" type=\"radio\" name=\"ver\" id=\"%s\"%s>", v.id, checked)
	}
	b.WriteString("<div class=\"app\"><header class=\"bar\"><p class=\"marca\">Box</p>")
	fmt.Fprintf(&b, "<h1>%s</h1>", html.EscapeString(titulo))
	fmt.Fprintf(&b, "<p class=\"pill\">%d PR</p>", len(piezas))
	b.WriteString("<p class=\"pill novota\">No vote</p></header><nav class=\"riel\">")
	for i, p := range piezas {
		tono := tonosPR[i%len(tonosPR)]
		fmt.Fprintf(&b, "<section class=\"pr\" style=\"--tono:%s\">", tono)
		fmt.Fprintf(&b, "<p class=\"prcab\"><span>%02d · %s</span>", i+1, html.EscapeString(p.w.ID))
		if p.w.ID == ancla.ID {
			b.WriteString("<em class=\"este\">this one</em>")
		}
		b.WriteString("</p>")
		fmt.Fprintf(&b, "<p class=\"prname\">%s</p>", html.EscapeString(tituloInforme(p.w)))
		for _, v := range vistas {
			if v.pr != i {
				continue
			}
			fmt.Fprintf(&b, "<label class=\"fila\" for=\"%s\">", v.id)
			if len(v.visual) > 0 {
				fmt.Fprintf(&b, "<img src=\"%s\" alt=\"\">", html.EscapeString(v.visual[0].src))
			} else {
				b.WriteString("<span class=\"hueco\"></span>")
			}
			fmt.Fprintf(&b, "<span><b class=\"accode\">%s</b><span class=\"actexto\">%s</span></span></label>",
				html.EscapeString(v.ac), html.EscapeString(v.texto))
		}
		b.WriteString("</section>")
	}
	b.WriteString("</nav><main class=\"escenario\">")
	for _, v := range vistas {
		fmt.Fprintf(&b, "<div class=\"para para-%s\" style=\"--tono:%s\">", v.id, v.tono)
		fmt.Fprintf(&b, "<div class=\"telon\"><p><span class=\"n\">%02d</span><span class=\"quien\">%s</span></p><p>%s",
			v.pr+1, html.EscapeString(tituloInforme(piezas[v.pr].w)), html.EscapeString(v.ac))
		if n := len(v.visual); n > 1 {
			fmt.Fprintf(&b, " · %d screenshots", n)
		}
		b.WriteString("</p></div>")
		if len(v.visual) == 0 {
			b.WriteString("<div class=\"vacio\">No screenshot</div>")
		} else {
			b.WriteString("<div class=\"marco\">")
			for _, a := range v.visual {
				b.WriteString("<figure>")
				ext := strings.ToLower(filepath.Ext(a.nombre))
				if ext == ".webm" || ext == ".mp4" {
					fmt.Fprintf(&b, "<video src=\"%s\" controls></video>", html.EscapeString(a.src))
				} else {
					fmt.Fprintf(&b, "<img src=\"%s\" alt=\"%s\">", html.EscapeString(a.src), html.EscapeString(v.ac))
				}
				fmt.Fprintf(&b, "<figcaption>%s", html.EscapeString(a.nombre))
				if a.aviso != "" {
					fmt.Fprintf(&b, " · <em>%s</em>", html.EscapeString(a.aviso))
				}
				b.WriteString("</figcaption></figure>")
			}
			b.WriteString("</div>")
		}
		b.WriteString("</div>")
	}
	b.WriteString("</main><aside class=\"ficha\">")
	for _, v := range vistas {
		p := piezas[v.pr]
		fmt.Fprintf(&b, "<div class=\"para para-%s\" style=\"--tono:%s\"><div class=\"cuerpo\">", v.id, v.tono)
		fmt.Fprintf(&b, "<p class=\"k\">PR %02d · %s</p>", v.pr+1, html.EscapeString(p.w.ID))
		fmt.Fprintf(&b, "<h2>%s</h2>", html.EscapeString(v.texto))
		if v.meta != "" {
			fmt.Fprintf(&b, "<p class=\"meta\">%s</p>", html.EscapeString(v.meta))
		}
		claseR, claseV := "no", "no"
		if v.rojoSi {
			claseR = "si"
		}
		if v.verdeSi {
			claseV = "si"
		}
		fmt.Fprintf(&b, "<p class=\"sellos\"><span class=\"%s\">%s</span><span class=\"%s\">%s</span></p>",
			claseR, html.EscapeString(v.rojo), claseV, html.EscapeString(v.verde))
		if p.w.Veredicto != nil && strings.TrimSpace(p.w.Veredicto.Nota) != "" {
			vto := p.w.Veredicto
			fmt.Fprintf(&b, "<blockquote><p>%s</p><footer>%s", html.EscapeString(strings.TrimSpace(vto.Nota)), html.EscapeString(vto.Quien))
			if sha := corto(vto.SHA); sha != "" {
				fmt.Fprintf(&b, " · %s", html.EscapeString(sha))
			}
			b.WriteString("</footer></blockquote>")
		} else {
			b.WriteString("<p class=\"sinnota\">No review note</p>")
		}
		escribirGates(&b, p.gates)
		for _, a := range v.otros {
			cuerpo, err := leerArtefacto(a.srcAbs)
			if err != nil {
				continue
			}
			if len(cuerpo) > 4000 {
				cuerpo = cuerpo[:4000]
			}
			fmt.Fprintf(&b, "<details><summary>%s</summary><pre>%s</pre></details>",
				html.EscapeString(a.nombre), html.EscapeString(string(cuerpo)))
		}
		b.WriteString("</div><p class=\"legal\">This file does not approve the PR. A person approves it after looking at it.</p></div>")
	}
	b.WriteString("</aside></div></body></html>")
	return b.String()
}

var tonosPR = []string{"#2B66E0", "#EE8A2B", "#0E7490", "#1B7A45"}

func armarVistas(ancla WI, piezas []piezaInforme) []vistaAC {
	var out []vistaAC
	for i, p := range piezas {
		tono := tonosPR[i%len(tonosPR)]
		archivos, _ := listarEvidencia(p.w.Worktree)
		journeys := []Journey{{Titulo: "No criteria"}}
		if p.w.Plan != nil && len(p.w.Plan.Journeys) > 0 {
			journeys = p.w.Plan.Journeys
		}
		for j, journey := range journeys {
			k := ClaveAC(journey.Titulo)
			ac := k
			if ac == "" {
				ac = "—"
			}
			texto := textoJourney(journey.Titulo, k)
			if texto == "" {
				texto = tituloInforme(p.w)
			}
			var meta []string
			if journey.Clase != "" {
				meta = append(meta, journey.Clase)
			}
			if len(journey.Stack) > 0 {
				meta = append(meta, strings.Join(journey.Stack, " · "))
			}
			rojo, rojoSi := "no initial red", false
			if h := p.w.Historial[k]; h != nil && h.Rojo {
				rojo, rojoSi = "failed before passing", true
			}
			verde, verdeSi := "no green in the report", false
			if p.final[k] == "passed" {
				verde, verdeSi = "green in the report", true
			}
			v := vistaAC{
				id: fmt.Sprintf("p%da%d", i, j), tono: tono, ac: ac, texto: texto,
				meta: strings.Join(meta, " · "), rojo: rojo, verde: verde,
				rojoSi: rojoSi, verdeSi: verdeSi, wi: p.w.ID, pr: i,
			}
			for _, a := range deEsteAC(archivos, k) {
				arch := vistaArch{
					nombre: filepath.Base(a),
					src:    rutaDesdeInforme(ancla.Worktree, p.w.Worktree, a),
					srcAbs: filepath.Join(p.w.Worktree, DirEvidencia, filepath.FromSlash(a)),
				}
				if tieneVisual([]string{a}) {
					arch.aviso = avisoCapturaChica(arch.srcAbs)
					v.visual = append(v.visual, arch)
				} else {
					v.otros = append(v.otros, arch)
				}
			}
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		out = []vistaAC{{id: "p0a0", tono: tonosPR[0], ac: "—", texto: tituloInforme(ancla), wi: ancla.ID}}
	}
	return out
}

func rutaDesdeInforme(ancla, dueno, rel string) string {
	origen := filepath.Join(ancla, ".caja")
	destino := filepath.Join(dueno, DirEvidencia, filepath.FromSlash(rel))
	r, err := filepath.Rel(origen, destino)
	if err != nil {
		return filepath.ToSlash(destino)
	}
	return filepath.ToSlash(r)
}

func tituloInforme(w WI) string {
	if t := strings.TrimSpace(w.Titulo); t != "" {
		return t
	}
	if w.ID == "" {
		return "Report"
	}
	return "Report " + w.ID
}

func textoJourney(titulo, clave string) string {
	t := strings.TrimSpace(titulo)
	pref := clave + ":"
	if clave != "" && strings.HasPrefix(strings.ToUpper(t), strings.ToUpper(pref)) {
		t = strings.TrimSpace(t[len(pref):])
	}
	if t == "" {
		return titulo
	}
	return t
}

func avisoCapturaChica(path string) string {
	ancho, alto, ok := medidasPNG(path)
	if !ok || (ancho >= 80 && alto >= 80) {
		return ""
	}
	return fmt.Sprintf("%d×%d screenshot, too small to read a screen", ancho, alto)
}

func medidasPNG(path string) (int, int, bool) {
	b, err := leerArtefacto(path)
	if err != nil || len(b) < 24 {
		return 0, 0, false
	}
	if string(b[:8]) != "\x89PNG\r\n\x1a\n" {
		return 0, 0, false
	}
	ancho := int(b[16])<<24 | int(b[17])<<16 | int(b[18])<<8 | int(b[19])
	alto := int(b[20])<<24 | int(b[21])<<16 | int(b[22])<<8 | int(b[23])
	if ancho <= 0 || alto <= 0 {
		return 0, 0, false
	}
	return ancho, alto, true
}

func escribirGates(b *strings.Builder, gates []GateInforme) {
	if len(gates) == 0 {
		b.WriteString("<p class=\"sinnota\">No gates in this run</p>")
		return
	}
	b.WriteString("<ul class=\"gates\">")
	for _, g := range gates {
		clase, marca := "mal", "failed"
		if g.Exit == 0 {
			clase, marca = "ok", "exit zero"
		} else if g.Preexisting {
			marca = "already like that"
		}
		fmt.Fprintf(b, "<li class=\"%s\"><span>%s</span><b>%s</b></li>", clase, html.EscapeString(g.Nombre), marca)
	}
	b.WriteString("</ul>")
}
