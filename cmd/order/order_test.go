package main

import (
	"strings"
	"testing"
	"time"
)

func TestTransitions(t *testing.T) {
	ok := [][2]string{{"new", "assembling"}, {"new", "cancelled"}, {"assembling", "delivering"}, {"delivering", "done"}}
	bad := [][2]string{{"new", "done"}, {"done", "new"}, {"cancelled", "new"}, {"delivering", "cancelled"}, {"new", "hacked"}}
	for _, c := range ok {
		if !canTransition(c[0], c[1]) {
			t.Errorf("%s -> %s must be allowed", c[0], c[1])
		}
	}
	for _, c := range bad {
		if canTransition(c[0], c[1]) {
			t.Errorf("%s -> %s must be forbidden", c[0], c[1])
		}
	}
}

func TestTrackingCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		c := newTrackingCode()
		if len(c) != 10 || strings.ContainsAny(c, "01OI") {
			t.Fatalf("bad code %q", c)
		}
		if seen[c] {
			t.Fatalf("duplicate code %q", c)
		}
		seen[c] = true
	}
}

func TestOrderValidate(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	good := func() orderInput {
		return orderInput{ShopID: 1, BouquetID: 1, CustomerName: "Анна", CustomerPhone: "+7 (999) 123-45-67",
			Address: "Арбат, 10", Lat: 55.75, Lon: 37.59, DeliveryDate: "2026-12-18", DeliverySlot: "12-15"}
	}
	in := good()
	if err := in.validate(now); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
	if in.CustomerPhone != "+79991234567" {
		t.Fatalf("phone not normalized: %s", in.CustomerPhone)
	}
	cases := map[string]func(*orderInput){
		"past date":  func(o *orderInput) { o.DeliveryDate = "2026-12-01" },
		"bad slot":   func(o *orderInput) { o.DeliverySlot = "03-06" },
		"bad phone":  func(o *orderInput) { o.CustomerPhone = "abc" },
		"no address": func(o *orderInput) { o.Address = "  " },
		"bad coords": func(o *orderInput) { o.Lat = 200 },
	}
	for name, mutate := range cases {
		in := good()
		mutate(&in)
		if in.validate(now) == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}
