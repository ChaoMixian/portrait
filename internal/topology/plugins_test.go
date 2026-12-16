package topology

import (
	pcrypto "portrait/internal/crypto"
	"strings"
	"testing"
)

func TestPluginDeploymentConvergence(t *testing.T) {
	ia, _ := pcrypto.GenerateNodeIdentity()
	ib, _ := pcrypto.GenerateNodeIdentity()
	a, b := NewCRDT(ia), NewCRDT(ib)
	da := PluginDeployment{ID: "monitor", Digest: strings.Repeat("a", 64), Enabled: true}
	ea, err := a.PutPluginDeployment(da)
	if err != nil {
		t.Fatal(err)
	}
	db := da
	db.Enabled = false
	eb, err := b.PutPluginDeployment(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Merge([]CRDTEntry{eb}); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Merge([]CRDTEntry{ea}); err != nil {
		t.Fatal(err)
	}
	if a.PluginDeployments()[0].Enabled != b.PluginDeployments()[0].Enabled {
		t.Fatal("concurrent declarations did not converge")
	}
	saved := a.AllEntries()
	restarted := NewCRDT(ia)
	if err = restarted.LoadEntries(saved); err != nil {
		t.Fatal(err)
	}
	if restarted.PluginDeployments()[0].Enabled != a.PluginDeployments()[0].Enabled {
		t.Fatal("restart lost intent")
	}
}
func TestPluginDeploymentValidation(t *testing.T) {
	d := PluginDeployment{ID: "monitor", Digest: strings.Repeat("a", 64), Enabled: true}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if !d.Matches() {
		t.Fatal("enabled deployment is not network-wide")
	}
	d.ID = "../escape"
	if d.Validate() == nil {
		t.Fatal("bad id accepted")
	}
	legacy := []byte(`{"id":"monitor","digest":"` + strings.Repeat("a", 64) + `","enabled":true,"nodes":["node"]}`)
	if err := validateEntryPayload("plugin:monitor", EntryKindPlugin, legacy); err == nil {
		t.Fatal("legacy node selector was accepted")
	}
}
