package platform

import (
	"math"
	"testing"
)

func TestDistanceKm(t *testing.T) {
	// Красная площадь → Сокол: около 9.4 км по прямой.
	d := DistanceKm(55.7539, 37.6208, 55.8051, 37.5146)
	if math.Abs(d-8.8) > 1.0 {
		t.Fatalf("unexpected distance %.2f km", d)
	}
	if DistanceKm(55.75, 37.62, 55.75, 37.62) != 0 {
		t.Fatal("distance to itself must be 0")
	}
}

func TestValidCoords(t *testing.T) {
	if !ValidCoords(55.75, 37.62) || ValidCoords(91, 0) || ValidCoords(0, 0) {
		t.Fatal("ValidCoords is wrong")
	}
}

func TestRedact(t *testing.T) {
	if got := redact("amqp://user:secret@rabbit-1:5672/"); got != "amqp://***@rabbit-1:5672/" {
		t.Fatalf("got %s", got)
	}
}
