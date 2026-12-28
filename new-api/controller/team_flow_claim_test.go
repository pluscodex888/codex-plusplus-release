package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamFlowClaimAuthorizationUsesAuthenticatedTokenDeadline(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		set   bool
		want  int64
	}{
		{"missing identity", nil, false, 0},
		{"wrong type", "2000", true, 0},
		{"expired", int64(1000), true, 0},
		{"invalid zero", int64(0), true, 0},
		{"unlimited remains bounded", int64(-1), true, 1600},
		{"shorter token", int64(1100), true, 1100},
		{"longer token", int64(10000), true, 1600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/", nil)
			if tc.set {
				c.Set("token_expired_time", tc.value)
			}
			got, err := teamFlowClaimAuthorizationExpiry(c, 1000)
			if tc.want == 0 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestTeamFlowClaimAuthorizationHonorsAuthenticatedDeviceDeadline(t *testing.T) {
	for _, expiry := range []int64{999000, 1000000, 1030500, 1700000} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", nil)
		c.Set("token_expired_time", int64(-1))
		source := dto.TeamCommandGatewaySource{}
		source.Device.AuthorizationExpiresAtMS = expiry
		c.Request = c.Request.WithContext(service.WithTeamCommandGatewaySource(c.Request.Context(), source))
		got, err := teamFlowClaimAuthorizationExpiry(c, 1000)
		if expiry <= 1000000 {
			require.Error(t, err)
			require.Zero(t, got)
		} else {
			require.NoError(t, err)
			require.Equal(t, min(int64(1600), expiry/1000), got)
		}
	}
}
