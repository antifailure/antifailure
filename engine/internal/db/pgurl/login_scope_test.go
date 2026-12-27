package pgurl

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestLoginKey(t *testing.T) {
	// Fixed answers from Python's hashlib.pbkdf2_hmac and hmac.digest.
	for range 2 {
		p := loginProvider(t, requirePostgres(t), "")
		p.admin = secrets.New("postgres://u:test@db.test:5432/db")
		p.hostport = "db.test:5432"
		m := loginMark{Role: 1, Database: 2, Nonce: "abc"}
		start := time.Now()
		proof := make(chan string, 1)
		go func() { proof <- p.loginProof("copy", m) }()
		password := p.loginPassword("copy")
		got := <-proof
		t.Logf("first password and proof took %s", time.Since(start))
		if password != "439f6f2b60d3b393157e1786b68f08ea4c48ea74da9cf40210227a81fb5ffb83" {
			t.Error("wrong password")
		}
		if got != "6b50b6b1015a3ef67df66091123d5717fa95f337a0f2af42c7438493d01e61f0" {
			t.Error("wrong proof")
		}
		p.admin = secrets.Value{}
		require.Equal(t, password, p.loginPassword("copy"))
		require.Equal(t, got, p.loginProof("copy", m))
	}
}

func TestLoginGroupScope(t *testing.T) {
	ctx := t.Context()
	local, owner, acl, reader, nested := testRole(), testRole(), testRole(), testRole(), testRole()
	roles := []string{local, owner, acl, reader, nested}
	p := loginProvider(t, requirePostgres(t), "CREATE TABLE item(id int); GRANT SELECT ON item TO "+strings.Join(roles, ","))
	onlyHere := testRole()
	for _, role := range append(roles, onlyHere) {
		require.NoError(t, p.exec(ctx, "CREATE ROLE "+role))
		t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP ROLE "+role)) })
	}
	require.NoError(t, p.exec(ctx, "GRANT "+reader+" TO "+nested))
	blocked := testRole()
	require.NoError(t, p.exec(ctx, "CREATE ROLE "+blocked+" LOGIN"))
	t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP ROLE "+blocked)) })
	owned := testRole()
	require.NoError(t, p.exec(ctx, "CREATE DATABASE "+owned+" OWNER "+owner))
	t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP DATABASE "+owned)) })
	other := testRole()
	require.NoError(t, p.exec(ctx, "CREATE DATABASE "+other))
	t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP DATABASE "+other)) })
	require.NoError(t, p.exec(ctx, "COMMENT ON DATABASE "+other+" IS 'plain text'"))
	require.NoError(t, p.exec(ctx, "GRANT CREATE ON DATABASE "+other+" TO "+acl))
	execURL(t, p.urlFor(other).Reveal(), "CREATE TABLE other_item(id int); GRANT SELECT ON other_item TO "+reader)

	require.NoError(t, p.exec(ctx, "GRANT CREATE ON DATABASE "+other+" TO "+blocked))
	p.seedSQL += "," + blocked
	g := refresh(t, p, ctx)
	for prefix, kind := range map[string]string{candidatePrefix: "candidate", branchPrefix: "branch"} {
		sibling := prefix + testRole()
		require.NoError(t, p.createDatabase(ctx, sibling, goldenPrefix+g.ID, meta{Antifailure: marker, Kind: kind}))
		t.Cleanup(func() { require.NoError(t, p.dropDatabase(context.Background(), sibling)) })
	}

	// Add one grant just to this copy before its login is made.
	env := testRole()
	name, err := branchName(env)
	require.NoError(t, err)
	record := meta{Antifailure: marker, Kind: "branch", Version: g.ID, EnvID: env, Pending: true}
	require.NoError(t, p.createDatabase(ctx, name, goldenPrefix+g.ID, record))
	t.Cleanup(func() { require.NoError(t, p.dropDatabase(context.Background(), name)) })
	execURL(t, p.urlFor(name).Reveal(), "GRANT SELECT ON item TO "+onlyHere)
	var notes []string
	p.ReportProgressTo(func(line string) { notes = append(notes, line) })
	b, err := p.Branch(ctx, g.ID, env)
	require.NoError(t, err)
	c := openAs(t, p, b)
	for _, role := range []string{onlyHere, local} {
		_, err = c.Exec(ctx, "SET ROLE "+role+"; SELECT * FROM item; RESET ROLE")
		require.NoError(t, err)
	}
	for why, role := range map[string]string{"owner": owner, "database grant": acl, "table grant": reader, "nested": nested} {
		_, err := c.Exec(ctx, "SET ROLE "+role)
		if err == nil {
			t.Errorf("got role with %s", why)
			_, err = c.Exec(ctx, "RESET ROLE")
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "42501")
		}
	}

	t.Run("before comment", func(t *testing.T) {
		stage := p.stageName(branchPrefix + testRole())
		require.NoError(t, p.exec(ctx, "CREATE DATABASE "+stage+" TEMPLATE "+goldenPrefix+g.ID+" ALLOW_CONNECTIONS false"))
		t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP DATABASE "+stage)) })
		conn := openAs(t, p, b)
		_, err := conn.Exec(ctx, "SET ROLE "+local+"; SELECT * FROM item")
		require.NoError(t, err)
	})
	t.Run("plain comment", func(t *testing.T) {
		sibling := branchPrefix + testRole()
		require.NoError(t, p.createDatabase(ctx, sibling, ""))
		t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP DATABASE "+sibling)) })
		require.NoError(t, p.exec(ctx, "COMMENT ON DATABASE "+sibling+" IS 'plain text'"))
		_, err := p.ConnString(ctx, b, provider.ConnDirect)
		require.NoError(t, err)
		require.NoError(t, p.exec(ctx, "GRANT CONNECT ON DATABASE "+sibling+" TO "+name))
		_, err = p.ConnString(ctx, b, provider.ConnDirect)
		require.ErrorContains(t, err, "cannot isolate")
	})

	// A grant made after setup can change what an existing group can do.
	require.NoError(t, p.exec(ctx, "GRANT "+reader+" TO "+local))
	_, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.ErrorContains(t, err, "cannot isolate")
	require.NoError(t, p.exec(ctx, "REVOKE "+reader+" FROM "+local))
	_, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)

	const advice = " For copies, use a separate group with no rights in your other databases."
	const plural = "The copy starts without the groups "
	const reason = ", because they also have rights in other databases on this server."
	omitted := []string{owner, acl, reader, nested}
	slices.Sort(omitted)
	require.Equal(t, []string{plural + strings.Join(omitted, ", ") + reason + advice}, notes)

	check := func(groups string, want []string) {
		t.Helper()
		p.seedSQL = "CREATE TABLE item(id int); GRANT SELECT ON item TO " + groups
		version := refresh(t, p, ctx)
		notes = nil
		branchOf(t, p, version.ID, testRole())
		require.Equal(t, want, notes)
	}
	check(local+","+blocked, nil)
	check(owner, []string{"The copy starts without the group " + owner + ", because it also has rights in other databases on this server." + advice})
	// A policy can let the group read a table that is open to everybody.
	execURL(t, p.urlFor(other).Reveal(), "CREATE POLICY mention ON other_item TO "+local+" USING (true)")
	check(local, []string{"The copy starts without the group " + local + ", because it also has rights in other databases on this server." + advice})
	unsafe := quoteIdent("a" + testRole() + "\nother line")
	require.NoError(t, p.exec(ctx, "CREATE ROLE "+unsafe))
	t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP ROLE "+unsafe)) })
	require.NoError(t, p.exec(ctx, "GRANT "+reader+" TO "+unsafe+", "+onlyHere+", "+local))
	check(unsafe, []string{"The copy starts without one group with rights in other databases on this server." + advice})
	all := append(roles, onlyHere)
	slices.Sort(all)
	check(strings.Join(all, ",")+","+unsafe, []string{plural + strings.Join(all[:5], ", ") + " and 2 more" + reason + advice})
}
