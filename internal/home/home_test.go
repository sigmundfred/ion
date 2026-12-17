package home

import (
	"path/filepath"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetRooms([]Room{{Name: "Salle de bain"}, {Name: "Salon"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetRooms([]Room{{Name: "A"}, {Name: "a"}}); err == nil {
		t.Fatal("duplicate names accepted")
	}
	if err := s.SetDashboard(Dashboard{Cols: 12, Widgets: []Widget{{ID: "w1", Dev: "n.l", X: 10, W: 3, H: 1}}}); err == nil {
		t.Fatal("widget outside the grid accepted")
	}
	if err := s.SetDashboard(Dashboard{Cols: 12, Widgets: []Widget{{ID: "w1", Dev: "n.l", X: 9, W: 3, H: 2}}}); err != nil {
		t.Fatal(err)
	}
	if ch, err := s.SetHistorised(Point{"n.t", "temperature.value"}, true); !ch || err != nil {
		t.Fatal(ch, err)
	}

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if r := s2.Rooms(); len(r) != 2 || r[0].ID != "salle-de-bain" {
		t.Fatalf("rooms %+v", r)
	}
	if d := s2.Dashboard(); len(d.Widgets) != 1 || d.Widgets[0].H != 2 {
		t.Fatalf("dashboard %+v", d)
	}
	if !s2.Historised("n.t", "temperature.value") || s2.Historised("n.t", "humidity.value") {
		t.Fatal("history not persisted")
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"Salle de bain": "salle-de-bain", "Entrée": "entree", "  Chambre 2 ": "chambre-2", "!!": "piece"} {
		if got := Slug(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestDeviceNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.NameOf("z.1", "1234_1"); got != "1234_1" {
		t.Fatalf("default name: %q", got)
	}
	if err := s.SetDeviceName("z.1", "  Détecteur \"Sonoff\" du salon "); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.NameOf("z.1", "1234_1"); got != `Détecteur "Sonoff" du salon` {
		t.Fatalf("stored name: %q", got)
	}
	if err := s2.SetDeviceName("z.1", ""); err != nil {
		t.Fatal(err)
	}
	if got := s2.NameOf("z.1", "1234_1"); got != "1234_1" {
		t.Fatalf("reset name: %q", got)
	}
}

func TestLinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.SetRooms([]Room{{Name: "Salon"}})
	s.SetDeviceName("deco.aa", "Téléphone")
	s.SetDeviceRoom("deco.aa", "salon")
	s.SetHistorised(Point{"deco.aa", "x-deco.presence.home"}, true)
	s.SetDashboard(Dashboard{Cols: 12, Widgets: []Widget{{ID: "w", Dev: "deco.aa", W: 2, H: 2}}})

	if obj, err := s.Link("tuya.p", "deco.aa"); err != nil || obj != "tuya.p" {
		t.Fatal(obj, err)
	}
	// linking to a member links to its object; an object brings its members
	s.Link("bbox.x", "bbox.y")
	if obj, _ := s.Link("deco.aa", "bbox.x"); obj != "tuya.p" {
		t.Errorf("link to a member went to %s", obj)
	}
	if _, err := s.Link("tuya.p", "bbox.y"); err == nil {
		t.Error("linking twice should fail")
	}
	s2, _ := Open(path)
	g := s2.Groups()
	if len(g) != 1 || len(g["tuya.p"]) != 3 {
		t.Fatalf("groups = %v", g)
	}
	if s2.NameOf("tuya.p", "") != "Téléphone" || s2.RoomOf("tuya.p", "") != "Salon" ||
		!s2.Historised("tuya.p", "x-deco.presence.home") || s2.Historised("deco.aa", "x-deco.presence.home") ||
		s2.Dashboard().Widgets[0].Dev != "tuya.p" {
		t.Error("user settings did not move to the object")
	}
	if s2.ObjectOf("bbox.y") != "tuya.p" {
		t.Error("ObjectOf")
	}

	if obj, err := s2.Unlink("bbox.y"); err != nil || obj != "tuya.p" {
		t.Fatal(obj, err)
	}
	if !s2.NotSame("bbox.y", "tuya.p") || len(s2.Groups()["tuya.p"]) != 2 {
		t.Error("unlink one member")
	}
	if _, err := s2.Unlink("tuya.p"); err != nil || len(s2.Groups()) != 0 {
		t.Error("dissolve", err)
	}
	if _, err := s2.Unlink("tuya.p"); err == nil {
		t.Error("unlink of a plain device should fail")
	}
	// linking again clears the refusal
	s2.Link("tuya.p", "bbox.y")
	if s2.NotSame("bbox.y", "tuya.p") {
		t.Error("NotSame kept after link")
	}
}
