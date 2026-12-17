package main

import (
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	to, msg, ok := render(Event{Type: "order.created", OrderID: 5, ShopID: 2, TrackingCode: "ABCDEFGH23", BouquetName: "Розы"})
	if !ok || to != "shop:2" || !strings.Contains(msg, "ABCDEFGH23") {
		t.Fatalf("created: %v %q %q", ok, to, msg)
	}
	to, msg, ok = render(Event{Type: "order.status_changed", Status: "delivering", CustomerPhone: "+79990001122", TrackingCode: "X"})
	if !ok || to != "sms:***1122" || !strings.Contains(msg, "передан курьеру") {
		t.Fatalf("status: %v %q %q", ok, to, msg)
	}
	if _, _, ok := render(Event{Type: "unknown"}); ok {
		t.Fatal("unknown event must be skipped")
	}
}
