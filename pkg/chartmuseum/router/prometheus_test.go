/*
Copyright The Helm Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPrometheusGetMetricsErrorReturnsNilWithoutPanic(t *testing.T) {
	p := &Prometheus{
		Ppg: PrometheusPushGateway{
			MetricsURL: "http://[::1]:namedport",
		},
	}

	assert.NotPanics(t, func() {
		got := p.getMetrics()
		assert.Nil(t, got)
	})
}

func TestPrometheusGetMetricsSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("# HELP test_metric example\ntest_metric 1\n"))
	}))
	defer srv.Close()

	p := &Prometheus{
		Ppg: PrometheusPushGateway{
			MetricsURL: srv.URL,
		},
	}

	got := p.getMetrics()
	assert.Equal(t, "# HELP test_metric example\ntest_metric 1\n", string(got))
}

func TestPrometheusSendMetricsToPushGatewayInvalidURLNoPanic(t *testing.T) {
	p := &Prometheus{
		Ppg: PrometheusPushGateway{
			PushGatewayURL: "http://invalid\x7furl",
		},
	}

	assert.NotPanics(t, func() {
		p.sendMetricsToPushGateway([]byte("test_metric 1\n"))
	})
}
