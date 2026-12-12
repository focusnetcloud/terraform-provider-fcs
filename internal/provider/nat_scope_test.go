package provider

import "testing"

func TestParseNATImportID(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  natScope
	}{
		{"gw/id", natScope{GatewayID: "gw", ID: "id"}},
		{"gw/cl/id", natScope{GatewayID: "gw", ClusterUUID: "cl", ID: "id"}},
		{"gw", natScope{}}, {"gw//id", natScope{}}, {"a/b/c/d", natScope{}},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got, err := parseNATImportID(tc.input)
			if (err != nil) != (tc.want == (natScope{})) || got != tc.want {
				t.Fatalf("parse = %+v, %v; want %+v", got, err, tc.want)
			}
			if got.query().Get("cluster_uuid") != tc.want.ClusterUUID || (tc.want.ClusterUUID == "" && got.query().Has("cluster_uuid")) {
				t.Fatalf("query = %v", got.query())
			}
		})
	}
}
