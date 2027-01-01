package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

func TestCommandHoldsCredential(t *testing.T) {
	t.Parallel()
	for command, want := range map[string]bool{
		"npm run migrate && npm run seed":                                                                           false,
		`pg_restore --no-owner -d "$DATABASE_URL" testdata/app.dump`:                                                false,
		"make seed EMAIL=ada@example.com":                                                                           false,
		`psql "postgres://app:$PGPASSWORD@localhost/app" -f seed.sql`:                                               false,
		`psql "postgres://app:${PGPASSWORD}@localhost/app" -f seed.sql`:                                             false,
		"PGPASSWORD=$SEED_PASSWORD npm run seed":                                                                    false,
		"npm run seed -- --token $SEED_TOKEN":                                                                       false,
		"npm run token seed":                                                                                        false,
		"psql postgres://localhost:5432/app -f seed.sql":                                                            false,
		"curl -s http://localhost:3000/seed?to=ada@example.com":                                                     false,
		`psql "postgres://admin:hunter2@db.example.com/app" -f seed.sql`:                                            true,
		"curl https://example.com/a.sql | psql postgres://me:pw@db.test/a":                                          true,
		"PGPASSWORD=hunter2 psql -h db.example.com -f seed.sql":                                                     true,
		`npm ci && API_KEY="abc123" npm run seed`:                                                                   true,
		"npm run seed -- --token abc123":                                                                            true,
		"npm run seed -- --db-password=abc123":                                                                      true,
		"npm run seed -- " + "gh" + "p_" + "0123456789abcdefghijklmnopqrstuvwxyz":                                   true,
		`psql "$DATABASE_URL" -c "update users set api_key = null"`:                                                 false,
		`go run ./cmd/seed --users=50 --secret-santa=true`:                                                          false,
		`SECRET_KEY_BASE_DUMMY=1 bin/rails db:setup`:                                                                false,
		`node scripts/seed.js --password-file ./dev.txt`:                                                            false,
		`npm run token:seed`:                                                                                        false,
		`npm run seed -- --tokens 50`:                                                                               false,
		`npm run password:reset -- --all`:                                                                           false,
		`mysql -u root -p"$MYSQL_PASSWORD" app < seed.sql`:                                                          false,
		`mysql -h 127.0.0.1 -P 3306 --protocol=tcp app < seed.sql`:                                                  false,
		`docker compose exec -T -e PGPASSWORD db psql -U app -f /seed.sql`:                                          false,
		`docker compose exec -T -e PGPASSWORD=$PGPASSWORD db psql -p 5432 -f /seed.sql`:                             false,
		`curl -u "$SEED_USER:$SEED_PASSWORD" http://localhost:3000/seed`:                                            false,
		`curl -H "Authorization: Bearer $SEED_TOKEN" http://localhost:3000/seed`:                                    false,
		`redis-cli -a "$REDIS_PASSWORD" flushall`:                                                                   false,
		`supabase db push --password "$DB_PASSWORD"`:                                                                false,
		`mkdir -p tmp && npx prisma db push --skip-generate && npx prisma db seed`:                                  false,
		`python manage.py loaddata --database default fixtures/users.json`:                                          false,
		`export PGPASSWORD=hunter2; psql -f seed.sql`:                                                               true,
		`env PGPASSWORD=hunter2 psql -f seed.sql`:                                                                   true,
		`PGPASSWORD=12345 psql -f seed.sql`:                                                                         true,
		`mysql --password=hunter2 app < seed.sql`:                                                                   true,
		`mysql --password hunter2 app < seed.sql`:                                                                   true,
		`docker compose exec -T -e PGPASSWORD=hunter2 db psql -f /seed.sql`:                                         true,
		`supabase db push --password hunter2`:                                                                       true,
		`supabase db push -p hunter2`:                                                                               true,
		`mysql -u root -phunter2 app < seed.sql`:                                                                    true,
		`mysql -uroot -p'hunter2' app < seed.sql`:                                                                   true,
		`mysqldump -h db -phunter2 app`:                                                                             true,
		`MYSQL_PWD=hunter2 mysql app < seed.sql`:                                                                    true,
		`DB_PASS=hunter2 npm run seed`:                                                                              true,
		`RAILS_MASTER_KEY=0123456789abcdef0123456789abcdef bin/rails db:seed`:                                       true,
		`curl -u admin:hunter2 https://example.com/seed.sql`:                                                        true,
		`curl -s --user admin:hunter2 https://example.com/seed.sql`:                                                 true,
		`curl -H "Authorization: Bearer hunter2" https://example.com/seed.sql`:                                      true,
		`curl -H "X-Api-Key: hunter2" https://example.com/seed.sql`:                                                 true,
		`curl "https://example.com/seed.sql?token=hunter2" | psql`:                                                  true,
		`curl "https://example.com/seed.sql?a=1&X-Amz-Signature=hunter2" | psql`:                                    true,
		`redis-cli -a hunter2 flushall`:                                                                             true,
		`sqlcmd -S db -P hunter2 -i seed.sql`:                                                                       true,
		`PGPASSWORD=$(gcloud secrets versions access latest --secret=seed-db) psql -f seed.sql`:                     false,
		`SEED_TOKEN=$(aws secretsmanager get-secret-value --secret-id seed/demo --query SecretString) npm run seed`: false,
		`GOOGLE_APPLICATION_CREDENTIALS=./dev.json npm run seed`:                                                    false,
		`psql --no-password app -f seed.sql`:                                                                        false,
		`psql "$DATABASE_URL" -c "update users set password = null"`:                                                false,
		`psql "$DATABASE_URL" -c "update users set reset_token = null, token = ''"`:                                 false,
		`docker compose -p shop exec -T db psql -U app -p 5432 -f /seed.sql`:                                        false,
		`supabase db push --include-all --password hunter2`:                                                         true,
		`npm run seed -- --reset --token hunter2hunter2`:                                                            true,
		`mysqldump --single-transaction --password hunter2 app`:                                                     true,
		`mariadb -u root -phunter2 app < seed.sql`:                                                                  true,
		`docker run --rm --env PGPASSWORD=hunter2 postgres:17 psql -h db -f /seed.sql`:                              true,
		"PGPASSWORD=`cat .pgpass` psql -f seed.sql":                                                                 false,
	} {
		assert.Equal(t, want, manifest.CommandHoldsCredential(command), command)
	}
}
