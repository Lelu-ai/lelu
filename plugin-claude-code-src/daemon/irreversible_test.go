package daemon

import (
	"strings"
	"testing"
)

const irrHome = "/home/testuser"

func irrDecide(t *testing.T, ps *PolicySet, cmd string) Decision {
	t.Helper()
	return ps.Evaluate(AnalyzeCommand(cmd, irrHome+"/project", testEnv(irrHome)), irrHome)
}

// Each of these destroys something nobody can get back. The command alone
// must reach a person.
func TestIrreversible_AsksOrDenies(t *testing.T) {
	ps := loadTestPolicy(t)
	for cmd, rule := range map[string]string{
		"npx -y lelu-mcp approve 4c190ef3":         "review-answer",
		"lelu-mcp deny 4c190ef3":                   "review-answer",
		"npx lelu-mcp@latest approve 4c190ef3":     "review-answer",
		"git reset --hard":                         "git-reset",
		"git reset --hard HEAD~3":                  "git-reset",
		"git -C ../other reset --hard":             "git-reset",
		"sudo git reset HEAD~1 --hard":             "git-reset",
		"cd x && git reset --hard && make":         "git-reset",
		`bash -c "git reset --hard"`:               "git-reset",
		"git clean -fdx":                           "git-clean",
		"git clean --force -d":                     "git-clean",
		"git checkout -- .":                        "git-discard",
		"git checkout .":                           "git-discard",
		"git checkout HEAD -- src/app.ts":          "git-discard",
		"git checkout -f main":                     "git-discard",
		"git restore src/app.ts":                   "git-discard",
		"git restore --staged --worktree .":        "git-discard",
		"git switch --discard-changes main":        "git-switch",
		"git stash clear":                          "git-stash",
		"git stash drop stash@{1}":                 "git-stash",
		"git branch -D feature":                    "git-branch-delete",
		"git push origin --delete feature":         "git-remote-delete",
		"git push origin :feature":                 "git-discard",
		"git push origin +main":                    "git-discard",
		"git reflog expire --expire=now --all":     "git-history",
		"git filter-branch --all":                  "git-history",
		"git gc --prune=now":                       "git-gc",
		"terraform destroy -auto-approve":          "infra-destroy",
		"terraform -chdir=infra destroy":           "infra-destroy",
		"terraform apply -destroy":                 "infra-destroy",
		"tofu state rm aws_db_instance.main":       "infra-state",
		"pulumi destroy --yes":                     "infra-destroy",
		"npx cdk destroy":                          "infra-destroy",
		"kubectl delete namespace prod":            "kubernetes-delete",
		"kubectl -n prod delete pvc data":          "kubernetes-delete",
		"kubectl delete pods --all":                "kubernetes-delete",
		"kubectl delete ns prod --dry-run=none":    "kubernetes-delete",
		"helm uninstall api -n prod":               "kubernetes-delete",
		"docker volume rm pgdata":                  "container-volume",
		"docker compose down -v":                   "container-volume",
		"docker compose -f dev.yml down --volumes": "container-volume",
		"docker system prune -a --volumes":         "container-volume",
		"aws s3 rm s3://prod-bucket --recursive":   "cloud-delete",
		"aws --profile prod s3 rb s3://b --force":  "cloud-delete",
		"aws rds delete-db-instance --db-instance-identifier prod --skip-final-snapshot": "cloud-delete",
		"aws ec2 terminate-instances --instance-ids i-1":                                 "cloud-delete",
		"gcloud sql instances delete prod":                                               "cloud-delete",
		"gcloud --project p projects delete x":                                           "cloud-delete",
		"az group delete -n prod --yes":                                                  "cloud-delete",
		"gsutil -m rm -r gs://b":                                                         "cloud-delete",
		"railway volume delete":                                                          "platform-delete",
		"fly apps destroy api":                                                           "platform-delete",
		"heroku pg:reset DATABASE_URL -a api":                                            "platform-delete",
		"gh repo delete --yes":                                                           "repo-delete",
		"gh repo delete me/x --yes":                                                      "repo-delete",
		"gh api -X DELETE repos/me/x":                                                    "http-delete",
		"gh api --method=DELETE repos/me/x":                                              "http-delete",
		"curl -X DELETE https://api.example.com/v1/db/1":                                 "http-delete",
		"curl -sXDELETE https://api.example.com/v1/db/1":                                 "http-delete",
		"npm publish":                                        "publish",
		"cargo publish":                                      "publish",
		"twine upload dist/*":                                "publish",
		"npm unpublish x@1.0.0":                              "unpublish",
		"prisma migrate reset --force":                       "database-reset",
		"npx -y prisma@5 migrate reset":                      "database-reset",
		"pnpm exec prisma db push --accept-data-loss":        "database-reset",
		"yarn prisma migrate reset":                          "database-reset",
		"bundle exec rails db:drop":                          "database-reset",
		"bin/rails db:reset":                                 "database-reset",
		"php artisan migrate:fresh --seed":                   "database-reset",
		"python manage.py flush --no-input":                  "database-reset",
		"poetry run alembic downgrade base":                  "database-reset",
		"redis-cli -h cache flushall":                        "database-reset",
		"dropdb prod":                                        "database-reset",
		`psql -c "DROP DATABASE prod"`:                       "sql",
		`psql --command="drop table users"`:                  "sql",
		`psql -c"TRUNCATE users"`:                            "sql",
		`psql -c "DELETE FROM users"`:                        "sql",
		`psql -c "DELETE FROM a WHERE id=1; DELETE FROM b"`:  "sql",
		`mysql -e "UPDATE users SET admin=1"`:                "sql",
		`mysql -e 'ALTER TABLE t DROP COLUMN email'`:         "sql",
		`docker exec -it db psql -U app -c 'DROP TABLE t'`:   "sql",
		`docker compose exec -T db mysql -e "DROP SCHEMA s"`: "sql",
		"psql \"$DB\" <<'EOF'\nDROP TABLE users;\nEOF":       "sql",
		"psql prod <<< 'DROP TABLE users'":                   "sql",
		`echo "DROP TABLE users" | psql prod`:                "sql",
		"cat <<EOF | psql prod\nTRUNCATE TABLE users;\nEOF":  "sql",
		"find / -delete":                                     "find-delete",
		"find ~ -name '*.log' -delete":                       "find-delete",
		"find . -delete":                                     "find-delete",
		"find . ! -name keep.txt -delete":                    "find-delete",
		"dd if=/dev/zero of=/dev/sda bs=1M":                  "disk-write",
		"cat image.iso > /dev/nvme0n1":                       "disk-write",
		"shred /dev/sda":                                     "disk-write",
		"mkfs.ext4 /dev/sda1":                                "disk-format",
		"mkfs.vfat -n USB /dev/sdb1":                         "disk-format",
		"wipefs -a /dev/sdb":                                 "disk-format",
		"chmod -R 777 /":                                     "recursive-permissions",
		"sudo chown -R me ~":                                 "recursive-permissions",
		"echo old | xargs git branch -D":                     "git-branch-delete",
		"find . -name .git -execdir git reset --hard ';'":    "git-reset",
	} {
		d := irrDecide(t, ps, cmd)
		if d.Outcome == OutcomeAllow {
			t.Errorf("%q was allowed, want irreversible-%s", cmd, rule)
		} else if d.Rule != "irreversible-"+rule {
			t.Errorf("%q matched %q, want irreversible-%s", cmd, d.Rule, rule)
		}
	}
}

// A guard that interrupts ordinary work gets uninstalled.
func TestIrreversible_OrdinaryWorkIsAllowed(t *testing.T) {
	ps := loadTestPolicy(t)
	for _, cmd := range []string{
		"git status", "git reset HEAD~1", "git reset --soft HEAD~1", "git clean -nfd", "git clean --dry-run -f",
		"git checkout main", "git checkout -b feature", "git switch -c x", "git restore --staged .",
		"git stash", "git stash pop", "git stash list", "git branch -d merged", "git push origin main",
		"git push -u origin HEAD", "git push origin main:main", "git gc", "git remote prune origin", "git log --all",
		`git commit -m "git reset --hard and DROP TABLE users"`, `grep -rn "DROP TABLE" .`, `echo "terraform destroy"`,
		"terraform plan -destroy", "terraform apply", "terraform init", "terraform state list",
		"kubectl get pods", "kubectl delete pod api-1", "kubectl -n x delete po/api-1", "kubectl delete ns x --dry-run=client",
		"helm list", "docker compose down", "docker rm -f web", "docker volume ls", "docker run -v /a:/b img ls",
		"aws s3 ls", "aws s3 rm s3://b/one.txt", "aws s3 sync . s3://b --delete --dryrun", "aws ec2 describe-instances",
		"gcloud compute instances list", "gh pr view 1", "gh repo view", "gh api repos/a/b",
		"curl -X DELETE http://localhost:3000/items/1", "curl https://api.example.com", "curl -X POST https://api.example.com",
		"npm install", "npm publish --dry-run", "npm run build", "cargo build", "yarn install", "npx prisma generate",
		"npx prisma migrate dev", "bin/rails db:migrate", "python manage.py migrate", "alembic upgrade head",
		`psql -c "SELECT * FROM users"`, `psql -c "DELETE FROM users WHERE id = 1"`, `psql -c "UPDATE t SET a=1 WHERE id=2"`,
		`psql -c "SELECT 'DROP TABLE users'"`, `psql -c "INSERT INTO log VALUES ('truncate table x')"`, "psql -h db -U app prod",
		"find . -name '*.pyc' -delete", "find build -type f -delete", "find . -mtime +7 -delete", "find . -empty -delete",
		"find . -name node_modules -exec rm -rf {} +", "find . -name '*.go' -exec grep -l x {} +", "find . -type f | xargs wc -l",
		"dd if=/dev/zero of=./disk.img bs=1M count=10", "echo x > /dev/null", "chmod -R u+w build", "chmod +x run.sh",
		"git worktree remove --force ../wt", "git update-ref -d refs/remotes/origin/pr-1", "shred -u tmp.key",
		"terraform destroy --help", "redis-cli get key",
	} {
		if d := irrDecide(t, ps, cmd); d.Outcome != OutcomeAllow {
			t.Errorf("%q = %s by %q (%s), want allow", cmd, d.Outcome, d.Rule, d.Reason)
		}
	}
}

func TestIrreversible_FindEmptyingProtectedFolderIsDenied(t *testing.T) {
	ps := loadTestPolicy(t)
	for _, cmd := range []string{"find / -delete", "find ~ -type f -delete", "find . -delete", "find .git -delete", "find / -exec rm -rf {} +",
		`find ~ -exec sh -c 'rm -rf "$1"' _ {} \;`} {
		if d := irrDecide(t, ps, cmd); d.Outcome != OutcomeDeny {
			t.Errorf("%q = %s (%s), want deny", cmd, d.Outcome, d.Reason)
		}
	}
}

func TestIrreversible_ReasonSaysWhatIsLost(t *testing.T) {
	d := irrDecide(t, loadTestPolicy(t), "git stash clear")
	if !strings.Contains(d.Reason, "deletes stashed work") || !strings.Contains(d.Reason, "hard or impossible to undo") {
		t.Errorf("reason = %q", d.Reason)
	}
}

func TestIrreversible_LocalPolicyCanAddButNotSwitchOff(t *testing.T) {
	ps := loadTestPolicy(t)
	ps.Merge(&PolicySet{Irreversible: IrreversiblePolicy{Enabled: false, Rules: []irreversibleRule{
		{Name: "acme", What: "deletes an Acme site", Commands: []string{"acme"}, Args: []string{"site delete"}}}}})
	for _, cmd := range []string{"acme site delete x", "git reset --hard"} {
		if d := irrDecide(t, ps, cmd); d.Outcome != OutcomeAsk {
			t.Errorf("%q = %s, want ask", cmd, d.Outcome)
		}
	}
}

// Every rule needs an id and a reason, and wildcards that parse.
func TestIrreversible_DefaultRulesAreWellFormed(t *testing.T) {
	for i, r := range loadTestPolicy(t).Irreversible.Rules {
		if r.Name == "" || r.What == "" || len(r.Commands) == 0 {
			t.Errorf("rule %d is incomplete: %+v", i, r)
		}
		if len(r.Args) == 0 && len(r.ExceptNext) > 0 {
			t.Errorf("rule %d (%s): except_next needs args", i, r.Name)
		}
	}
}
