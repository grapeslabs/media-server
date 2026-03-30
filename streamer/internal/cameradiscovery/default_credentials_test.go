package cameradiscovery

import "testing"

func TestDefaultCredentialsForVendorIncludesVendorAndGeneric(t *testing.T) {
	list := defaultCredentialsForVendor("hikvision")
	if len(list) == 0 {
		t.Fatalf("expected non-empty credentials list")
	}

	if !hasCredential(list, "admin", "12345") {
		t.Fatalf("expected hikvision vendor credential admin/12345")
	}
	if !hasCredential(list, "admin", "admin") {
		t.Fatalf("expected generic credential admin/admin")
	}
}

func hasCredential(list []CameraCredential, username string, password string) bool {
	for _, cred := range list {
		if cred.Username == username && cred.Password == password {
			return true
		}
	}
	return false
}
