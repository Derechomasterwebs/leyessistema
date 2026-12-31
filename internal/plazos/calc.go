package plazos

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// CalendarSnapshot supplies stored holidays and calendar metadata for a calculation.
type CalendarSnapshot struct {
	Holidays   map[string][]Holiday // key: YYYY-MM-DD
	LoadedYear map[int]bool
	Fuentes    map[int][]FuenteUsada
	NotasCCAA  map[int][]string
}

// Calculate computes a Spanish judicial or administrative deadline with a full day-by-day trace.
func Calculate(in CalcInput, snap CalendarSnapshot) (CalcResult, error) {
	if in.Cantidad <= 0 || in.Cantidad > 3650 {
		return CalcResult{}, fmt.Errorf("la cantidad debe estar entre 1 y 3650")
	}
	notif, err := parseISODate(in.FechaNotificacion)
	if err != nil {
		return CalcResult{}, err
	}

	orden := strings.ToLower(strings.TrimSpace(in.Orden))
	switch orden {
	case OrdenCivil, OrdenSocial, OrdenContencioso, OrdenPenal, OrdenAdministrativo:
	default:
		orden = OrdenCivil
	}

	unidad := strings.ToLower(strings.TrimSpace(in.Unidad))
	switch unidad {
	case UnidadDiasHabiles, UnidadDiasNaturales, UnidadMeses, UnidadAnios:
	default:
		unidad = UnidadDiasHabiles
	}

	ccaa := strings.ToLower(strings.TrimSpace(in.CCAA))
	if !IsValidCCAA(ccaa) {
		return CalcResult{}, fmt.Errorf("comunidad autónoma no válida: %q", in.CCAA)
	}

	if len(in.FestivosLocales) > 30 {
		return CalcResult{}, fmt.Errorf("demasiados festivos locales (máximo 30)")
	}
	localSet := make(map[string]bool)
	for _, raw := range in.FestivosLocales {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		lt, err := parseISODate(raw)
		if err != nil {
			return CalcResult{}, fmt.Errorf("festivo local inválido %q: %w", raw, err)
		}
		localSet[dateKey(lt)] = true
	}

	res := CalcResult{
		FechaNotificacion:      dateKey(notif),
		FechaNotificacionHuman: formatDateHuman(notif),
		Orden:                  orden,
		OrdenLabel:             OrdenLabel(orden),
		CCAA:                   ccaa,
		CCAALabel:              CCAAName(ccaa),
		Unidad:                 unidad,
		Cantidad:               in.Cantidad,
		ExcepcionAplicada:      in.Excepcion,
		VencimientoHora:        "24:00",
		BaseLegal:              baseLegal(orden, unidad, in.Excepcion),
		Avisos:                 []string{},
		Fuentes:                []FuenteUsada{},
		Dias:                   []DiaDetalle{},
	}

	// Rule helper: determines whether a day is non-working under the selected order & exception.
	checkInhabil := func(d time.Time) (bool, string, string) {
		// Penal instrucción: all days and hours are working (art. 184.1 LOPJ / 201 LECrim).
		if orden == OrdenPenal && in.Excepcion {
			return false, "", ""
		}

		if d.Weekday() == time.Saturday {
			return true, "Sábado", ""
		}
		if d.Weekday() == time.Sunday {
			return true, "Domingo", ""
		}

		k := dateKey(d)
		if localSet[k] {
			return true, "Festivo local (añadido manualmente)", ""
		}

		// August & Dec 24 - Jan 6 judicial non-working periods (art. 183 LOPJ, LO 14/2022).
		agostoInhabil := orden != OrdenAdministrativo && !in.Excepcion
		navidadInhabil := orden != OrdenAdministrativo && !in.Excepcion
		if orden == OrdenContencioso && in.Excepcion {
			// Art. 128.2 LJCA exception makes August working for fundamental rights.
			agostoInhabil = false
			navidadInhabil = true
		}

		// Check official BOE holidays first so the specific holiday reason shows up clearly.
		if list := snap.Holidays[k]; len(list) > 0 {
			for _, h := range list {
				if h.Ambito == "nacional" {
					motivo := h.Motivo
					if motivo == "" {
						motivo = "Festivo nacional"
					}
					return true, "Festivo nacional (BOE): " + motivo, h.FuenteBOEID
				}
			}
			for _, h := range list {
				if h.Ambito == "autonomico" && (ccaa == "" || h.CCAA == ccaa) {
					if ccaa != "" && h.CCAA == ccaa {
						motivo := h.Motivo
						if motivo == "" {
							motivo = "Festivo autonómico"
						}
						return true, "Festivo autonómico " + CCAAName(ccaa) + " (BOE): " + motivo, h.FuenteBOEID
					}
				}
			}
		}

		if agostoInhabil && d.Month() == time.August {
			return true, "Agosto inhábil (art. 183 LOPJ / art. 130.2 LEC)", ""
		}
		if navidadInhabil && ((d.Month() == time.December && d.Day() >= 24) || (d.Month() == time.January && d.Day() <= 6)) {
			return true, "Periodo inhábil de Navidad 24 dic–6 ene (art. 183 LOPJ, LO 14/2022)", ""
		}

		return false, "", ""
	}

	// Track which years are touched so we can attach sources and warn about missing BOE years.
	touchedYears := map[int]bool{notif.Year(): true}

	// Notification day row
	notifEtiqueta := "Notificación"
	notifMotivo := "Día de notificación (no computa; el plazo empieza al día siguiente)"
	startBase := notif
	if in.NotificacionProcuradores && orden != OrdenAdministrativo {
		// Art. 151.2 LEC: service through Colegio de Procuradores takes effect the next working day.
		next := notif.AddDate(0, 0, 1)
		for {
			touchedYears[next.Year()] = true
			inh, _, _ := checkInhabil(next)
			if !inh {
				break
			}
			next = next.AddDate(0, 0, 1)
		}
		startBase = next
		notifMotivo = "Recepción vía Colegio de Procuradores (art. 151.2 LEC: se tiene por realizada el siguiente día hábil)"
	}
	res.FechaInicioEfectiva = dateKey(startBase)

	res.Dias = append(res.Dias, DiaDetalle{
		Fecha:      dateKey(notif),
		FechaHuman: formatDateHuman(notif),
		DiaSemana:  spanishWeekdays[notif.Weekday()],
		Estado:     "notificacion",
		Etiqueta:   notifEtiqueta,
		Motivo:     notifMotivo,
	})

	// If Procuradores shifted the effective notification date, show intermediate days too.
	for d := notif.AddDate(0, 0, 1); d.Before(startBase); d = d.AddDate(0, 0, 1) {
		inh, motivo, src := checkInhabil(d)
		if !inh {
			motivo = "Día previo a efectos del art. 151.2 LEC"
		}
		res.Dias = append(res.Dias, DiaDetalle{
			Fecha:       dateKey(d),
			FechaHuman:  formatDateHuman(d),
			DiaSemana:   spanishWeekdays[d.Weekday()],
			Estado:      "inhabil",
			Etiqueta:    "Inhábil",
			Motivo:      motivo,
			FuenteBOEID: src,
		})
		res.DiasExcluidos++
	}
	if startBase.After(notif) {
		res.Dias = append(res.Dias, DiaDetalle{
			Fecha:      dateKey(startBase),
			FechaHuman: formatDateHuman(startBase),
			DiaSemana:  spanishWeekdays[startBase.Weekday()],
			Estado:     "notificacion",
			Etiqueta:   "Notif. efectiva",
			Motivo:     "Fecha efectiva de notificación (art. 151.2 LEC); el cómputo arranca al día siguiente",
		})
	}

	var venc time.Time

	switch unidad {
	case UnidadDiasHabiles:
		counted := 0
		cur := startBase.AddDate(0, 0, 1)
		for counted < in.Cantidad {
			touchedYears[cur.Year()] = true
			inh, motivo, src := checkInhabil(cur)
			if inh {
				res.Dias = append(res.Dias, DiaDetalle{
					Fecha:       dateKey(cur),
					FechaHuman:  formatDateHuman(cur),
					DiaSemana:   spanishWeekdays[cur.Weekday()],
					Estado:      "inhabil",
					Etiqueta:    "Excluido",
					Motivo:      motivo,
					FuenteBOEID: src,
				})
				res.DiasExcluidos++
			} else {
				counted++
				estado := "cuenta"
				etiqueta := fmt.Sprintf("Día %d de %d", counted, in.Cantidad)
				motivoCuenta := "Día hábil"
				if counted == in.Cantidad {
					estado = "vencimiento"
					etiqueta = fmt.Sprintf("Vencimiento (día %d)", counted)
					motivoCuenta = "Último día del plazo (hasta las 24:00)"
					venc = cur
				}
				res.Dias = append(res.Dias, DiaDetalle{
					Fecha:      dateKey(cur),
					FechaHuman: formatDateHuman(cur),
					DiaSemana:  spanishWeekdays[cur.Weekday()],
					Estado:     estado,
					NumeroDia:  counted,
					Etiqueta:   etiqueta,
					Motivo:     motivoCuenta,
				})
				res.DiasContados++
			}
			cur = cur.AddDate(0, 0, 1)
		}

	case UnidadDiasNaturales:
		cur := startBase.AddDate(0, 0, 1)
		for i := 1; i <= in.Cantidad; i++ {
			touchedYears[cur.Year()] = true
			estado := "cuenta"
			etiqueta := fmt.Sprintf("Día %d de %d", i, in.Cantidad)
			motivo := "Día natural"
			if i == in.Cantidad {
				inh, inhMotivo, src := checkInhabil(cur)
				if inh {
					res.Dias = append(res.Dias, DiaDetalle{
						Fecha:       dateKey(cur),
						FechaHuman:  formatDateHuman(cur),
						DiaSemana:   spanishWeekdays[cur.Weekday()],
						Estado:      "inhabil",
						Etiqueta:    "Prórroga",
						Motivo:      "Último día inhábil (" + inhMotivo + "); se prorroga al siguiente hábil",
						FuenteBOEID: src,
					})
					res.DiasExcluidos++
					cur = cur.AddDate(0, 0, 1)
					for {
						touchedYears[cur.Year()] = true
						inh2, inhMotivo2, src2 := checkInhabil(cur)
						if !inh2 {
							break
						}
						res.Dias = append(res.Dias, DiaDetalle{
							Fecha:       dateKey(cur),
							FechaHuman:  formatDateHuman(cur),
							DiaSemana:   spanishWeekdays[cur.Weekday()],
							Estado:      "inhabil",
							Etiqueta:    "Prórroga",
							Motivo:      inhMotivo2,
							FuenteBOEID: src2,
						})
						res.DiasExcluidos++
						cur = cur.AddDate(0, 0, 1)
					}
				}
				estado = "vencimiento"
				etiqueta = "Vencimiento"
				motivo = "Último día del plazo (hasta las 24:00)"
				venc = cur
			}
			res.Dias = append(res.Dias, DiaDetalle{
				Fecha:      dateKey(cur),
				FechaHuman: formatDateHuman(cur),
				DiaSemana:  spanishWeekdays[cur.Weekday()],
				Estado:     estado,
				NumeroDia:  i,
				Etiqueta:   etiqueta,
				Motivo:     motivo,
			})
			res.DiasContados++
			cur = cur.AddDate(0, 0, 1)
		}

	case UnidadMeses, UnidadAnios:
		var target time.Time
		if unidad == UnidadMeses {
			target = addMonthsClamped(startBase, in.Cantidad)
			if orden == OrdenContencioso && !in.Excepcion && crossesAugust(startBase, target) {
				// Art. 128.2 LJCA: August is suspended in administrative litigation deadlines by months too.
				target = addMonthsClamped(target, 1)
				res.Avisos = append(res.Avisos, "Contencioso-Administrativo (art. 128.2 LJCA): el plazo atraviesa agosto y se ha añadido un mes adicional por suspensión estival.")
			}
		} else {
			target = addMonthsClamped(startBase, in.Cantidad*12)
		}

		// Record intermediate days concisely if <= 120 days; otherwise summarize ends + skipped last days.
		totalSpan := int(target.Sub(startBase).Hours() / 24)
		if totalSpan <= 120 {
			for d := startBase.AddDate(0, 0, 1); d.Before(target); d = d.AddDate(0, 0, 1) {
				touchedYears[d.Year()] = true
				res.Dias = append(res.Dias, DiaDetalle{
					Fecha:      dateKey(d),
					FechaHuman: formatDateHuman(d),
					DiaSemana:  spanishWeekdays[d.Weekday()],
					Estado:     "cuenta",
					Etiqueta:   "Fecha a fecha",
					Motivo:     "Cómputo de fecha a fecha",
				})
				res.DiasContados++
			}
		} else {
			res.DiasContados = totalSpan - 1
			res.Avisos = append(res.Avisos, fmt.Sprintf("Por tratarse de un plazo largo (%d días), la tabla omite los días intermedios del tramo de fecha a fecha.", totalSpan))
		}

		cur := target
		for {
			touchedYears[cur.Year()] = true
			inh, motivo, src := checkInhabil(cur)
			if !inh {
				break
			}
			res.Dias = append(res.Dias, DiaDetalle{
				Fecha:       dateKey(cur),
				FechaHuman:  formatDateHuman(cur),
				DiaSemana:   spanishWeekdays[cur.Weekday()],
				Estado:      "inhabil",
				Etiqueta:    "Prórroga",
				Motivo:      "Cae en inhábil (" + motivo + "); se prorroga al primer día hábil siguiente",
				FuenteBOEID: src,
			})
			res.DiasExcluidos++
			cur = cur.AddDate(0, 0, 1)
		}
		venc = cur
		res.DiasContados++
		res.Dias = append(res.Dias, DiaDetalle{
			Fecha:      dateKey(venc),
			FechaHuman: formatDateHuman(venc),
			DiaSemana:  spanishWeekdays[venc.Weekday()],
			Estado:     "vencimiento",
			Etiqueta:   "Vencimiento",
			Motivo:     "Último día del plazo de fecha a fecha (hasta las 24:00)",
		})
	}

	res.FechaVencimiento = dateKey(venc)
	res.FechaVencimientoHuman = formatDateHuman(venc)

	// Grace day until 15:00 on the next working day (art. 135.5 LEC) for judicial orders.
	if orden != OrdenAdministrativo {
		g := venc.AddDate(0, 0, 1)
		for {
			touchedYears[g.Year()] = true
			inh, motivo, src := checkInhabil(g)
			if !inh {
				break
			}
			res.Dias = append(res.Dias, DiaDetalle{
				Fecha:       dateKey(g),
				FechaHuman:  formatDateHuman(g),
				DiaSemana:   spanishWeekdays[g.Weekday()],
				Estado:      "inhabil",
				Etiqueta:    "Salto gracia",
				Motivo:      motivo,
				FuenteBOEID: src,
			})
			g = g.AddDate(0, 0, 1)
		}
		res.TieneDiaGracia = true
		res.FechaGracia = dateKey(g)
		res.FechaGraciaHuman = formatDateHuman(g)
		res.GraciaHora = "15:00"
		res.Dias = append(res.Dias, DiaDetalle{
			Fecha:      dateKey(g),
			FechaHuman: formatDateHuman(g),
			DiaSemana:  spanishWeekdays[g.Weekday()],
			Estado:     "gracia",
			Etiqueta:   "Día de gracia (15:00)",
			Motivo:     "Presentación permitida hasta las 15:00 horas del día hábil siguiente al vencimiento (art. 135.5 LEC)",
		})
	}

	endDay := venc
	if res.TieneDiaGracia {
		endDay, _ = parseISODate(res.FechaGracia)
	}
	res.DiasTotalesCalendario = int(endDay.Sub(notif).Hours() / 24)

	// Attach sources and warnings for touched years.
	years := make([]int, 0, len(touchedYears))
	for y := range touchedYears {
		years = append(years, y)
	}
	sort.Ints(years)
	seenSrc := map[string]bool{}
	for _, y := range years {
		if !snap.LoadedYear[y] {
			if orden == OrdenAdministrativo {
				res.Avisos = append(res.Avisos, fmt.Sprintf("Año %d aún no cargado del BOE: en ese tramo solo se excluyen sábados, domingos y festivos locales manuales.", y))
			} else {
				res.Avisos = append(res.Avisos, fmt.Sprintf("Año %d aún no cargado del BOE: en ese tramo solo se excluyen fines de semana, agosto, 24 dic–6 ene y festivos locales manuales.", y))
			}
		}
		for _, f := range snap.Fuentes[y] {
			key := fmt.Sprintf("%d-%s-%s", y, f.Tipo, f.BOEID)
			if !seenSrc[key] {
				seenSrc[key] = true
				res.Fuentes = append(res.Fuentes, f)
			}
		}
		if ccaa != "" {
			for _, nota := range snap.NotasCCAA[y] {
				if matchesCCAANote(ccaa, nota) {
					res.Avisos = append(res.Avisos, nota)
				}
			}
		}
	}

	if len(localSet) == 0 {
		res.Avisos = append(res.Avisos, "No se han indicado festivos locales (hasta 2 al año por municipio). Si coincide alguno en la sede judicial, añádelo manualmente.")
	}

	res.ResumenTexto = buildSummaryText(res)
	return res, nil
}

func addMonthsClamped(t time.Time, months int) time.Time {
	year := t.Year()
	month := int(t.Month()) + months
	for month > 12 {
		year++
		month -= 12
	}
	for month < 1 {
		year--
		month += 12
	}
	day := t.Day()
	lastDay := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

func crossesAugust(start, end time.Time) bool {
	for d := start.AddDate(0, 0, 1); !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Month() == time.August {
			return true
		}
	}
	return false
}

func matchesCCAANote(ccaa, note string) bool {
	nl := strings.ToLower(note)
	switch ccaa {
	case "canarias":
		return strings.Contains(nl, "canarias") || strings.Contains(nl, "tenerife") || strings.Contains(nl, "palma") || strings.Contains(nl, "hierro")
	case "cataluna":
		return strings.Contains(nl, "catalu") || strings.Contains(nl, "arán") || strings.Contains(nl, "aran")
	default:
		return strings.Contains(nl, ccaa)
	}
}

func baseLegal(orden, unidad string, excepcion bool) string {
	switch orden {
	case OrdenAdministrativo:
		if unidad == UnidadMeses || unidad == UnidadAnios {
			return "Art. 30.4 y 30.5 Ley 39/2015 (LPAC): cómputo de fecha a fecha; si el último día es inhábil, se prorroga al siguiente hábil."
		}
		return "Art. 30.2 y 30.3 Ley 39/2015 (LPAC): excluye sábados, domingos y festivos; sin periodo inhábil en agosto ni Navidad."
	case OrdenPenal:
		if excepcion {
			return "Art. 184.1 LOPJ y art. 201 LECrim: en fase de instrucción penal todos los días y horas del año son hábiles."
		}
		return "Arts. 182–185 LOPJ (LO 14/2022) y arts. 133 y 135.5 LEC supletorios."
	case OrdenSocial:
		if excepcion {
			return "Art. 43.4 LRJS: en modalidades exceptuadas (despido, vacaciones, tutela DF, etc.), agosto y Navidad son hábiles."
		}
		return "Arts. 182–185 LOPJ (LO 14/2022), art. 43 LRJS y art. 135.5 LEC (día de gracia hasta las 15:00)."
	case OrdenContencioso:
		if excepcion {
			return "Art. 128.2 LJCA: en protección de derechos fundamentales agosto es hábil; Navidad según art. 183 LOPJ."
		}
		return "Art. 128.2 LJCA, arts. 182–185 LOPJ (LO 14/2022) y art. 135.5 LEC (día de gracia hasta las 15:00)."
	default:
		if excepcion {
			return "Art. 131 LEC: en actuaciones urgentes agosto y el periodo navideño son hábiles."
		}
		return "Arts. 182–185 LOPJ (LO 14/2022) y arts. 130, 133 y 135.5 LEC (día de gracia hasta las 15:00)."
	}
}

func buildSummaryText(r CalcResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Cálculo orientativo de plazo (%s)\n", r.OrdenLabel)
	fmt.Fprintf(&b, "Ámbito: %s\n", r.CCAALabel)
	fmt.Fprintf(&b, "Notificación: %s\n", r.FechaNotificacionHuman)
	fmt.Fprintf(&b, "Plazo: %d %s\n", r.Cantidad, r.Unidad)
	fmt.Fprintf(&b, "Vencimiento (24:00): %s\n", r.FechaVencimientoHuman)
	if r.TieneDiaGracia {
		fmt.Fprintf(&b, "Día de gracia (hasta las %s): %s\n", r.GraciaHora, r.FechaGraciaHuman)
	}
	fmt.Fprintf(&b, "Días contados: %d | Días excluidos: %d\n", r.DiasContados, r.DiasExcluidos)
	if len(r.Fuentes) > 0 {
		ids := make([]string, 0, len(r.Fuentes))
		for _, f := range r.Fuentes {
			ids = append(ids, f.BOEID)
		}
		fmt.Fprintf(&b, "Fuentes BOE: %s\n", strings.Join(ids, ", "))
	}
	b.WriteString("Aviso: cálculo orientativo sin garantías ni valor jurídico vinculante. Comprobar festivos locales y sede judicial.")
	return b.String()
}
