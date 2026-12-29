HOST ?= ubuntu@mundungus
# Where the local preview reads repositories from. The default is filled by
# cloning the listed projects from HOST_GIT.
ROOT ?= dist/repos
HOST_GIT ?= git@mundungus:/srv/git
OUT ?= out

.PHONY: build serve test repos deploy

build: $(if $(filter dist/repos,$(ROOT)),repos)
	go run . build -config projects.json -root $(ROOT) -out $(OUT)

repos:
	@mkdir -p dist/repos
	@for name in $$(jq -r '.projects[].name' projects.json); do \
		if [ -d dist/repos/$$name.git ]; then git -C dist/repos/$$name.git remote update --prune; \
		else git clone --mirror $(HOST_GIT)/$$name.git dist/repos/$$name.git; fi || exit 1; \
	done

# Uses the blog's CSS from this repository. Netlify's _headers are not applied.
serve: build
	go run . serve -out $(OUT) -static ../static -static ../themes/codegoalie/static

test:
	go test ./...

deploy: test
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/gitsite .
	ssh $(HOST) 'mkdir -p .local/bin .config/gitsite .config/systemd/user'
	scp dist/gitsite $(HOST):.local/bin/gitsite.new
	scp projects.json $(HOST):.config/gitsite/projects.json.new
	scp gitsite.service gitsite.timer $(HOST):.config/systemd/user/
	ssh $(HOST) 'mv .local/bin/gitsite.new .local/bin/gitsite && mv .config/gitsite/projects.json.new .config/gitsite/projects.json && systemctl --user daemon-reload && systemctl --user enable --now gitsite.timer'
