package wcs

import (
	"net/url"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
)

func TestCoverageProjectionPlan(t *testing.T) {
	_, ws, source := testHandler()
	_, cov := ws.GetCoverage("demo")
	cov.Projection = &projection.Plan{Target: 3857, Read: []int{3857}}
	settings := ws.Settings.WCS
	settings.Extensions = []string{extCRS}
	settings.AllowedOutputCRS = []string{"EPSG:3857"}
	settings.AllowedSubsettingCRS = []string{"EPSG:3857"}
	for _, version := range []string{"2.0.1", "2.1.0"} {
		registry := newCapabilityRegistry(version, settings)
		q := url.Values{"SUBSETTINGCRS": {"EPSG:3857"}, "SUBSET": {"x(1200000,1400000)", "y(2000000,2200000)"}}
		plan, err := buildCoveragePlan(q, version, &source.info, cov, registry)
		if err != nil || plan.outputInfo.SRID != 4326 {
			t.Fatal(plan, err)
		}
		q.Set("OUTPUTCRS", "EPSG:3857")
		plan, err = buildCoveragePlan(q, version, &source.info, cov, registry)
		if err != nil || plan.outputInfo.Envelope != [4]float64{1200000, 2000000, 1400000, 2200000} || plan.outputInfo.SRID != 3857 {
			t.Fatal(plan, err)
		}
		q.Set("OUTPUTCRS", "EPSG:2154")
		if _, err = buildCoveragePlan(q, version, &source.info, cov, registry); err == nil || err.Locator != "outputCrs" {
			t.Fatal(err)
		}
		q.Set("OUTPUTCRS", "EPSG:3857")
		cov.Projection.Issues = []projection.Issue{{Operation: "read", CRS: "EPSG:3857"}}
		if _, err = buildCoveragePlan(q, version, &source.info, cov, registry); err != nil {
			t.Fatal(err)
		}
		cov.Projection.WCS = &projection.WCSOperations{Output: []int{3857}}
		if _, err = buildCoveragePlan(q, version, &source.info, cov, registry); err == nil || err.Locator != "subsettingCrs" {
			t.Fatal(err)
		}
		cov.Projection.WCS = &projection.WCSOperations{Subsetting: []int{3857}}
		if _, err = buildCoveragePlan(q, version, &source.info, cov, registry); err == nil || err.Locator != "outputCrs" {
			t.Fatal(err)
		}
		cov.Projection.WCS = nil
		cov.Projection.Issues = nil
	}
}

func TestCoverageAuthorityOrder(t *testing.T) {
	_, ws, source := testHandler()
	_, cov := ws.GetCoverage("demo")
	info := source.info
	info.CRS, info.SRID = "EPSG:3035", 3035
	info.OriginX, info.OriginY = 4300000, 3200030
	info.ResolutionX, info.ResolutionY = 5, -10
	info.Envelope = [4]float64{4300000, 3200000, 4300020, 3200030}
	w := datasource.CoverageWindow{Width: 4, Height: 3}
	for _, body := range []string{string(coverageDescriptionXML("2.0.1", cov, &info, nil)), string(gmlCoverage("2.0.1", cov, &info, w, nil, "cid:test"))} {
		for _, want := range []string{"<gml:pos>3.200025e+06 4.3000025e+06</gml:pos>", ">0 5</gml:offsetVector>", ">-10 0</gml:offsetVector>"} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %s in %s", want, body)
			}
		}
	}
	for _, body := range []string{string(coverageDescriptionXML("2.1.0", cov, &info, nil)), string(gmlCoverage("2.1.0", cov, &info, w, nil, "cid:test"))} {
		if !strings.Contains(body, `axisLabels="y x"`) || !strings.Contains(body, `lowerBound="3.200005e+06" upperBound="3.200025e+06"`) || !strings.Contains(body, `axisLabels="i j"`) {
			t.Fatal(body)
		}
	}
}
