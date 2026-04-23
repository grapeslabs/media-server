package probe

import "testing"

func TestInferFromScopesDecodesModelAndInfersVendor(t *testing.T) {
	scopes := []string{
		"onvif://www.onvif.org/hardware/tc-c35ms%20spec%3Ai3%2Fa%2FE%2FY%2FM%2F2.8-12mm%2Fv4.0",
	}
	vendor, model := inferFromScopes(scopes)
	if vendor != "tiandy" {
		t.Fatalf("vendor=%q want=%q", vendor, "tiandy")
	}
	wantModel := "tc-c35ms spec:i3/a/e/y/m/2.8-12mm/v4.0"
	if model != wantModel {
		t.Fatalf("model=%q want=%q", model, wantModel)
	}
}

func TestInferFromScopesDecodesManufacturer(t *testing.T) {
	scopes := []string{
		"onvif://www.onvif.org/manufacturer/Hikvision%20Digital%20Technology%20Co.%2CLtd",
		"onvif://www.onvif.org/hardware/ds-2cd2043g2",
	}
	vendor, model := inferFromScopes(scopes)
	if vendor != "hikvision" {
		t.Fatalf("vendor=%q want=%q", vendor, "hikvision")
	}
	if model != "ds-2cd2043g2" {
		t.Fatalf("model=%q want=%q", model, "ds-2cd2043g2")
	}
}
