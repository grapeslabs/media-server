package cameradiscovery

import "strings"

type CameraCredential struct {
	Username string
	Password string
}

var genericDefaultCredentials = []CameraCredential{
	{Username: "admin", Password: "admin"},
	{Username: "admin", Password: "12345"},
	{Username: "admin", Password: "123456"},
	{Username: "admin", Password: "password"},
	{Username: "root", Password: "root"},
	{Username: "root", Password: "admin"},
}

var vendorDefaultCredentials = map[string][]CameraCredential{
	"hikvision": {
		{Username: "admin", Password: "12345"},
		{Username: "admin", Password: "123456"},
		{Username: "admin", Password: "admin12345"},
	},
	"dahua": {
		{Username: "admin", Password: "admin"},
		{Username: "admin", Password: "123456"},
		{Username: "888888", Password: "888888"},
	},
	"uniview": {
		{Username: "admin", Password: "123456"},
		{Username: "admin", Password: "admin123"},
	},
	"hanwha": {
		{Username: "admin", Password: "4321"},
		{Username: "admin", Password: "admin"},
	},
	"axis": {
		{Username: "root", Password: "pass"},
		{Username: "root", Password: "root"},
	},
	"reolink": {
		{Username: "admin", Password: ""},
		{Username: "admin", Password: "admin"},
	},
	"vivotek": {
		{Username: "root", Password: "root"},
		{Username: "admin", Password: "12345"},
	},
	"xm": {
		{Username: "admin", Password: ""},
		{Username: "admin", Password: "admin"},
		{Username: "admin", Password: "123456"},
	},
	"tiandy": {
		{Username: "admin", Password: "admin"},
		{Username: "admin", Password: "123456"},
	},
	"milesight": {
		{Username: "admin", Password: "ms1234"},
		{Username: "admin", Password: "admin"},
	},
}

func defaultCredentialsForVendor(vendor string) []CameraCredential {
	v := strings.ToLower(strings.TrimSpace(vendor))
	out := make([]CameraCredential, 0, 12)
	seen := make(map[string]struct{}, 12)

	appendCreds := func(list []CameraCredential) {
		for _, cred := range list {
			username := strings.TrimSpace(cred.Username)
			if username == "" {
				continue
			}
			key := username + "\x00" + cred.Password
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, CameraCredential{Username: username, Password: cred.Password})
		}
	}

	if list, ok := vendorDefaultCredentials[v]; ok {
		appendCreds(list)
	}
	appendCreds(genericDefaultCredentials)
	return out
}
