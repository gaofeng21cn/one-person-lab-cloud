package coordination

import (
	"slices"
	"testing"

	"opl-cloud/services/fabric/internal/fabric"
)

func TestAvailableCapacityZones(t *testing.T) {
	tests := []struct {
		name      string
		preflight CapacityPreflightResult
		want      []string
	}{
		{
			name: "filters mixed availability to available zones only",
			preflight: CapacityPreflightResult{
				Zones: []string{"na-siliconvalley-1", "na-siliconvalley-2"},
				ZoneAvailability: []fabric.ServerlessCapacityZone{
					{Zone: "na-siliconvalley-1", Available: false},
					{Zone: "na-siliconvalley-2", Available: true},
				},
			},
			want: []string{"na-siliconvalley-2"},
		},
		{
			name: "returns empty when all declared zones are unavailable",
			preflight: CapacityPreflightResult{
				Zones: []string{"na-siliconvalley-1", "na-siliconvalley-2"},
				ZoneAvailability: []fabric.ServerlessCapacityZone{
					{Zone: "na-siliconvalley-1", Available: false},
					{Zone: "na-siliconvalley-2", Available: false},
				},
			},
			want: nil,
		},
		{
			name: "falls back to Zones when ZoneAvailability is empty",
			preflight: CapacityPreflightResult{
				Zones: []string{"local"},
			},
			want: []string{"local"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := availableCapacityZones(tc.preflight)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("availableCapacityZones() = %v, want %v", got, tc.want)
			}
		})
	}
}
