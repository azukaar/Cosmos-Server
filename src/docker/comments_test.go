package docker

import "testing"

func TestPreserveComposeCommentLabels(t *testing.T) {
	current := map[string]string{
		"cosmos.compose.services.web.image": "pin exact build",
		"cosmos.compose.services.web.0":     "#8080:8080",
		"cosmos.stack":                      "mine",
	}

	// An update form sends no comment labels: they all survive.
	got := preserveComposeCommentLabels(map[string]string{"user": "keep"}, current)
	for _, k := range []string{"cosmos.compose.services.web.image", "cosmos.compose.services.web.0"} {
		if got[k] != current[k] {
			t.Errorf("comment label %s lost: %q", k, got[k])
		}
	}
	if _, ok := got["cosmos.stack"]; ok {
		t.Error("non-comment label of the running container must not leak into the update")
	}
	if got["user"] != "keep" {
		t.Error("labels the update carries must be kept")
	}

	// A comment the update explicitly rewrites wins over the stored one.
	got = preserveComposeCommentLabels(
		map[string]string{"cosmos.compose.services.web.image": "new comment"},
		current,
	)
	if got["cosmos.compose.services.web.image"] != "new comment" {
		t.Error("updated comment must not be overwritten by the stored one")
	}
	if got["cosmos.compose.services.web.0"] != current["cosmos.compose.services.web.0"] {
		t.Error("untouched comment must survive")
	}

	// nil incoming map with comments to preserve: they come back.
	got = preserveComposeCommentLabels(nil, current)
	if len(got) != 2 {
		t.Errorf("expected 2 preserved comment labels, got %d", len(got))
	}

	// Nothing to preserve: the map is returned unchanged.
	got = preserveComposeCommentLabels(map[string]string{"a": "b"}, map[string]string{"c": "d"})
	if len(got) != 1 || got["a"] != "b" {
		t.Error("update without comment labels must not be modified")
	}
}
