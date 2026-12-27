package insights

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/volume"
)

// The statements are what each tool sent to Postgres 17 for these files.
func TestPlace_TheCallOfAToolThatWritesTheSQL(t *testing.T) {
	t.Parallel()
	const rails = `class Widen < ActiveRecord::Migration[7.1]
  def up
    change_column :orders, :total, :bigint
    add_index :orders, :note
    add_index :orders, [:user_id, :note], unique: true
    change_column_null :orders, :note, false
    add_index :users, :nick
    add_reference :orders, :buyer
    add_check_constraint :orders, "total > 0", name: "total_ok"
  end

  def down
    change_column :orders, :total, :integer
    change_column_null :orders, :note, true
  end
end
`
	const django = `class Migration(migrations.Migration):
    operations = [
        migrations.AddIndex(
            model_name="order",
            index=models.Index(fields=["note"], name="note_idx"),
        ),
        migrations.AlterField(
            model_name="order",
            name="total",
            field=models.BigIntegerField(),
        ),
        migrations.AddField(
            model_name="order",
            name="buyer",
            field=models.ForeignKey(null=True, to="shop.buyer"),
        ),
    ]
`
	const knex = `exports.up = async (knex) => {
  await knex.schema.alterTable('orders', (t) => {
    t.bigInteger('total').alter();
    t.index(['user_id'], 'by_user');
    t.foreign('user_id').references('users.id');
  });
};
exports.down = async (knex) => {
  await knex.schema.alterTable('orders', (t) => {
    t.integer('total').alter();
  });
};
`
	const alembic = `def upgrade():
    op.alter_column('orders', 'total', type_=sa.BigInteger())
    op.create_index(
        'ix_orders_note', 'orders', ['note'])
    op.create_foreign_key('fk_user', 'orders', 'users', ['user_id'], ['id'])


def downgrade():
    op.alter_column('orders', 'total', type_=sa.Integer())
`
	files := fstest.MapFS{
		"db/migrate/1_widen.rb": {Data: []byte(rails)}, "shop/migrations/0002_wide.py": {Data: []byte(django)},
		"migrations/3_wide.js": {Data: []byte(knex)}, "alembic/versions/4_wide.py": {Data: []byte(alembic)},
	}
	for _, c := range []struct{ file, table, sql, at string }{
		{"db/migrate/1_widen.rb", "orders", `ALTER TABLE "orders" ALTER COLUMN "total" TYPE bigint`, "line 3"},
		{"db/migrate/1_widen.rb", "orders", `CREATE INDEX "index_orders_on_note" ON "orders" ("note")`, "line 4"},
		{"db/migrate/1_widen.rb", "orders", `CREATE UNIQUE INDEX "index_orders_on_user_id_and_note" ON "orders" ("user_id", "note")`, "line 5"},
		{"db/migrate/1_widen.rb", "orders", `ALTER TABLE "orders" ALTER COLUMN "note" SET NOT NULL`, "line 6"},
		{"shop/migrations/0002_wide.py", "shop_order", `CREATE INDEX "note_idx" ON "shop_order" ("note")`, "line 3"},
		{"shop/migrations/0002_wide.py", "shop_order", `ALTER TABLE "shop_order" ALTER COLUMN "total" TYPE bigint USING "total"::bigint`, "line 7"},
		{"migrations/3_wide.js", "orders", `create index "by_user" on "orders" ("user_id")`, "line 4"},
		{"migrations/3_wide.js", "orders", `alter table "orders" alter column "total" type bigint using ("total"::bigint)`, "line 3"},
		{"alembic/versions/4_wide.py", "orders", `ALTER TABLE orders ALTER COLUMN total TYPE BIGINT`, "line 2"},
		{"alembic/versions/4_wide.py", "orders", `CREATE INDEX ix_orders_note ON orders (note)`, "line 3"},
		{"alembic/versions/4_wide.py", "orders", `ALTER TABLE orders ADD CONSTRAINT fk_user FOREIGN KEY(user_id) REFERENCES users (id)`, "line 5"},
		{"db/migrate/1_widen.rb", "orders", `ALTER TABLE "orders" ADD CONSTRAINT total_ok CHECK (total > 0)`, "line 9"},
		{"shop/migrations/0002_wide.py", "shop_order", `ALTER TABLE "shop_order" ADD COLUMN "buyer_id" integer NULL CONSTRAINT "fk" REFERENCES "shop_buyer"("id") DEFERRABLE`, "line 12"},
		{"migrations/3_wide.js", "orders", `alter table "orders" add constraint "orders_user_id_foreign" foreign key ("user_id") references "users" ("id")`, "line 5"},
		// The call is about another table, another column, or no call says it all.
		{"db/migrate/1_widen.rb", "orders", `CREATE INDEX "index_orders_on_nick" ON "orders" ("nick")`, ""},
		{"db/migrate/1_widen.rb", "orders", `CREATE INDEX "index_orders_on_buyer_id" ON "orders" ("buyer_id")`, "line 8"},
		{"db/migrate/1_widen.rb", "orders", `CREATE INDEX "both" ON "orders" ("note", "total")`, ""},
		{"shop/migrations/0002_wide.py", "shop_order", `CREATE INDEX "other_idx" ON "shop_order" ("other")`, ""},
	} {
		waits := []Wait{{raw: c.sql, Table: c.table}}
		Place(files, waits, []string{c.file})
		want := ""
		if c.at != "" {
			want = c.file + ", " + c.at
		}
		require.Equal(t, want, waits[0].At(), c.sql)
	}

	// The reference makes the same index as the call after it.
	both := []Wait{{raw: `CREATE INDEX "i" ON "orders" ("buyer_id")`, Table: "orders"}}
	Place(fstest.MapFS{"db/migrate/1.rb": {Data: []byte("def up\n  add_reference :orders, :buyer\n  add_index :orders, :buyer_id\n")}}, both, nil)
	require.Equal(t, "db/migrate/1.rb", both[0].At())
	// Two calls that fit equally well.
	const widen = `ALTER TABLE "orders" ALTER COLUMN "total" TYPE bigint`
	one := "def up\n  change_column :orders, :total, :bigint\n"
	waits := []Wait{{raw: widen, Table: "orders"}, {raw: widen, Table: "orders"}}
	Place(fstest.MapFS{"db/migrate/1.rb": {Data: []byte(one + "  change_column :orders, :total, :bigint\n")}}, waits[:1], nil)
	require.Equal(t, "db/migrate/1.rb", waits[0].At())
	Place(fstest.MapFS{"db/migrate/1.rb": {Data: []byte(one)}, "db/migrate/2.rb": {Data: []byte(one)}}, waits[1:], nil)
	require.Empty(t, waits[1].At())
	// This change has no such call. The old migration has one, and it is not the one that ran.
	Place(fstest.MapFS{"db/migrate/1.rb": {Data: []byte(one)}, "db/migrate/2.rb": {Data: []byte("def up\n")}}, waits[1:], []string{"db/migrate/2.rb"})
	require.Empty(t, waits[1].At())
}

// UPDATE for two seconds, then an ALTER TABLE of 100 ms: only the 100 ms grow with the rows.
func TestExtrapolate_CountsTheWaitAndNotTheTransaction(t *testing.T) {
	t.Parallel()
	r := &Rehearsal{
		Locks:      []LockHold{{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 2300}, {Table: "users", Mode: "RowExclusiveLock", HeldMS: 2300}},
		Waits:      []Wait{{Table: "orders", Stops: StopsAll, MS: 900, HeldMS: 100}, {Table: "orders", Stops: StopsRows, MS: 2000, HeldMS: 2000}},
		BranchRows: map[string]int64{"orders": 1000, "users": 1000},
	}
	Extrapolate(r, &volume.Profile{Tables: []volume.Table{{Name: "public.orders", Rows: 10_000, Analyzed: true},
		{Name: "public.users", Rows: 10_000, Analyzed: true}}}, "")
	require.Len(t, r.Extrapolations, 1)
	require.InDelta(t, 1000, r.Extrapolations[0].AtThisRateMS, 1)
}
