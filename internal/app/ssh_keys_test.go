package app

import (
	"io"
	"strings"
	"testing"
)

func TestTUIExportsOnlySavedSSHPublicAliasesAndAuthorizesThem(t *testing.T) {
	source := Store{Dir: t.TempDir()}
	m := newTUI(source, empty())
	m.tab = 2
	m = openUIOperation(t, m, "key.create")
	setField(t, m.form, "name", "laptop")
	setField(t, m.form, "role", sshKeyRole)
	m = runUIForm(t, m)
	private, err := m.config.SSHPrivateKey("laptop")
	if err != nil {
		t.Fatal(err)
	}
	if validateAlias(Remote{Type: aliasSSHKey, Value: string(private)}) == nil {
		t.Fatal("an SSH private key was accepted as a public alias")
	}
	m = openUIOperation(t, m, "key.save-alias")
	setField(t, m.form, "name", "laptop-public")
	m = runUIForm(t, m)
	bundle, err := source.ExportEmbeddedAliases("test password", "test password")
	if err != nil {
		t.Fatal(err)
	}

	server := Store{Dir: t.TempDir()}
	if err := server.Update(func(c *Config) error {
		c.Keys["host"] = testIdentity("server", 41)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ImportEmbeddedAliases(bundle, "test password", false); err != nil {
		t.Fatal(err)
	}
	config, err := server.Load()
	if err != nil {
		t.Fatal(err)
	}
	public := m.config.Keys["laptop"].Public
	if len(config.Keys) != 1 || len(config.Remotes) != 1 || config.Remotes["laptop-public"] != (Remote{Type: aliasSSHKey, Value: public}) {
		t.Fatal("bundle did not transfer exactly the SSH public alias")
	}
	m = openUIOperation(t, newTUI(server, config), "service.add")
	for key, value := range map[string]string{
		"name": "shell", "kind": "serve", "ports": "ssh", "server-key": "host", "ssh-key-refs": "alias:laptop-public",
	} {
		setField(t, m.form, key, value)
	}
	m = runUIForm(t, m)
	args, err := server.command(m.config, m.config.Services["shell"])
	if err != nil || !containsString(args, "--ssh-authorized-keys="+public) {
		t.Fatal("selected public key was not applied to serve", err)
	}
	if err := server.deleteAlias("laptop-public"); err == nil {
		t.Fatal("authorized public alias could be deleted while in use")
	}
	if err := runWithStore(server, []string{"alias", "set", "laptop-public", "--name=renamed"}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	config, err = server.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(config.Services["shell"].SSHKeyRefs, "alias:renamed") {
		t.Fatal("renaming broke the service reference")
	}
}
