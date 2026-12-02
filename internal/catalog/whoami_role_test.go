package catalog

import "testing"

func TestWhoAmIRoles(t *testing.T) {
	cases := []struct {
		w            WhoAmI
		spaces, slot bool
	}{
		{WhoAmI{}, false, false},
		{WhoAmI{Admin: true}, true, true}, // older server: admin decides
		{WhoAmI{CatalogRole: "read"}, false, false},
		{WhoAmI{CatalogRole: "write"}, false, true},
		{WhoAmI{CatalogRole: "manage"}, true, true},
	}
	for _, c := range cases {
		if got := c.w.CanManageSpaces(); got != c.spaces {
			t.Errorf("%+v spaces = %v", c.w, got)
		}
		if got := c.w.CanWriteCatalogSlots(); got != c.slot {
			t.Errorf("%+v slots = %v", c.w, got)
		}
	}
}
