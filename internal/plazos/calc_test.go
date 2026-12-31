package plazos

import (
	"testing"
	"time"
)

func emptySnap(loadedYears ...int) CalendarSnapshot {
	ly := map[int]bool{}
	for _, y := range loadedYears {
		ly[y] = true
	}
	return CalendarSnapshot{
		Holidays:   map[string][]Holiday{},
		LoadedYear: ly,
		Fuentes:    map[int][]FuenteUsada{},
		NotasCCAA:  map[int][]string{},
	}
}

func TestCalculateCivilCrossesAugust(t *testing.T) {
	// Notified Tuesday 2026-07-28, 20 working days (Civil, Madrid).
	// Jul 29, 30, 31 = days 1..3. August skipped. Sep 1..23 = days 4..20 (17 weekdays).
	// Grace day = Thu 2026-09-24 15:00.
	res, err := Calculate(CalcInput{
		FechaNotificacion: "2026-07-28",
		Cantidad:          20,
		Unidad:            UnidadDiasHabiles,
		Orden:             OrdenCivil,
		CCAA:              "madrid",
	}, emptySnap(2026))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.FechaVencimiento != "2026-09-23" {
		t.Fatalf("expected vencimiento 2026-09-23, got %s", res.FechaVencimiento)
	}
	if !res.TieneDiaGracia || res.FechaGracia != "2026-09-24" || res.GraciaHora != "15:00" {
		t.Fatalf("expected grace day 2026-09-24 15:00, got %+v", res)
	}
	if len(res.Dias) == 0 {
		t.Fatal("expected detailed day-by-day trace")
	}
}

func TestCalculateCivilVsSocialExceptionChristmas(t *testing.T) {
	// Notified Thu 2026-12-17, 10 working days.
	snap := emptySnap(2026, 2027)
	snap.Holidays["2026-12-25"] = []Holiday{{Year: 2026, Fecha: "2026-12-25", Ambito: "nacional", Motivo: "Navidad"}}
	snap.Holidays["2027-01-01"] = []Holiday{{Year: 2027, Fecha: "2027-01-01", Ambito: "nacional", Motivo: "Año Nuevo"}}
	snap.Holidays["2027-01-06"] = []Holiday{{Year: 2027, Fecha: "2027-01-06", Ambito: "nacional", Motivo: "Epifanía del Señor"}}

	civil, err := Calculate(CalcInput{
		FechaNotificacion: "2026-12-17",
		Cantidad:          10,
		Unidad:            UnidadDiasHabiles,
		Orden:             OrdenCivil,
		CCAA:              "madrid",
	}, snap)
	if err != nil {
		t.Fatalf("civil error: %v", err)
	}
	// Days 1..4: Dec 18, 21, 22, 23. Dec 24..Jan 6 skipped. Days 5..10: Jan 7, 8, 11, 12, 13, 14.
	if civil.FechaVencimiento != "2027-01-14" || civil.FechaGracia != "2027-01-15" {
		t.Fatalf("expected civil 2027-01-14 / grace 2027-01-15, got %s / %s", civil.FechaVencimiento, civil.FechaGracia)
	}

	socialUrg, err := Calculate(CalcInput{
		FechaNotificacion: "2026-12-17",
		Cantidad:          10,
		Unidad:            UnidadDiasHabiles,
		Orden:             OrdenSocial,
		CCAA:              "madrid",
		Excepcion:         true,
	}, snap)
	if err != nil {
		t.Fatalf("social error: %v", err)
	}
	// Dec 18, 21, 22, 23, 24 (5), Dec 28, 29, 30, 31 (9), Jan 4 (10).
	if socialUrg.FechaVencimiento != "2027-01-04" {
		t.Fatalf("expected social urgent 2027-01-04, got %s", socialUrg.FechaVencimiento)
	}
}

func TestCalculateContenciosoMesesCrossesAugust(t *testing.T) {
	// 2 months from 2026-07-15 crosses August -> adds 1 month -> 2026-10-15.
	res, err := Calculate(CalcInput{
		FechaNotificacion: "2026-07-15",
		Cantidad:          2,
		Unidad:            UnidadMeses,
		Orden:             OrdenContencioso,
		CCAA:              "madrid",
	}, emptySnap(2026))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.FechaVencimiento != "2026-10-15" {
		t.Fatalf("expected 2026-10-15, got %s", res.FechaVencimiento)
	}
}

func TestCalculatePenalInstruccionAndLocalHoliday(t *testing.T) {
	res, err := Calculate(CalcInput{
		FechaNotificacion: "2026-05-01",
		Cantidad:          5,
		Unidad:            UnidadDiasHabiles,
		Orden:             OrdenPenal,
		Excepcion:         true,
	}, emptySnap(2026))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.FechaVencimiento != "2026-05-06" {
		t.Fatalf("expected penal instruccion 2026-05-06, got %s", res.FechaVencimiento)
	}

	// Local holiday on Fri 2026-05-15 (San Isidro) pushes civil 2-day deadline from Wed 13 to Mon 18.
	resLocal, err := Calculate(CalcInput{
		FechaNotificacion: "2026-05-13",
		Cantidad:          2,
		Unidad:            UnidadDiasHabiles,
		Orden:             OrdenCivil,
		CCAA:              "madrid",
		FestivosLocales:   []string{"2026-05-15"},
	}, emptySnap(2026))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resLocal.FechaVencimiento != "2026-05-18" {
		t.Fatalf("expected 2026-05-18 with local holiday, got %s", resLocal.FechaVencimiento)
	}
}

func TestCalculateAdministrativoNoGraceNoAugust(t *testing.T) {
	res, err := Calculate(CalcInput{
		FechaNotificacion: "2026-07-31",
		Cantidad:          3,
		Unidad:            UnidadDiasHabiles,
		Orden:             OrdenAdministrativo,
		CCAA:              "madrid",
	}, emptySnap(2026))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Aug 3, 4, 5
	if res.FechaVencimiento != "2026-08-05" {
		t.Fatalf("expected 2026-08-05, got %s", res.FechaVencimiento)
	}
	if res.TieneDiaGracia {
		t.Fatal("administrative deadline should not have LEC grace day")
	}
}

func TestPickPivotCandidates(t *testing.T) {
	pivot := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	winStart := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	maxDate := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)

	visited := map[string]string{
		"2026-11-15": "ok",
		"2026-11-14": "404",
		"2026-11-16": "error", // must be retried
	}
	picks := PickPivotCandidates(pivot, winStart, winEnd, maxDate, visited, 10)
	if len(picks) != 10 {
		t.Fatalf("expected 10 picks, got %d: %v", len(picks), picks)
	}
	for _, p := range picks {
		if p == "2026-11-15" || p == "2026-11-14" {
			t.Fatalf("must not repeat ok/404 date %s", p)
		}
		if p > "2026-11-18" {
			t.Fatalf("must not exceed maxDate, got %s", p)
		}
	}
	if picks[0] != "2026-11-16" {
		t.Fatalf("expected closest error date 2026-11-16 first, got %s", picks[0])
	}
}
