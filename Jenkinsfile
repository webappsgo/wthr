pipeline {
    agent none

    triggers {
        // Daily binary build at 3am UTC and devel image rebuild at 4am UTC.
        cron('0 3 * * *\n0 4 * * *')
    }

    environment {
        PROJECT_NAME = 'wthr'
        PROJECT_ORG = 'webappsgo'
        INTERNAL_NAME = 'wthr'
        PROJECT_TMP_DIR = "${env.TMPDIR ?: env.HOME + '/.local/tmp'}/${PROJECT_ORG}/${INTERNAL_NAME}"
        BINDIR = "${PROJECT_TMP_DIR}/go/bin"
        RELDIR = "${PROJECT_TMP_DIR}/go/release"
        GO_CACHE = "${PROJECT_TMP_DIR}/go/mod"
        GO_BUILD = "${PROJECT_TMP_DIR}/go/build"
        ARCHIVE_DIR = ".ci-tmp/${BUILD_TAG}/${PROJECT_ORG}/${INTERNAL_NAME}/release"

        // =========================================================================
        // GIT PROVIDER CONFIGURATION
        // Uncomment ONE block below based on your git hosting platform
        // =========================================================================

        // ----- GITHUB (default) -----
        GIT_FQDN = 'github.com'
        GIT_CREDENTIALS_ID = 'github-token'
        REGISTRY = "ghcr.io/${PROJECT_ORG}/${PROJECT_NAME}"
        DOCS_URL = "https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}/tree/main/docs"

        // ----- GITEA / FORGEJO (self-hosted) -----
        // GIT_FQDN = '<git-server-domain>'
        // GIT_CREDENTIALS_ID = 'gitea-token'
        // REGISTRY = "${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}"

        // ----- GITLAB (gitlab.com or self-hosted) -----
        // GIT_FQDN = 'gitlab.com'  // or your self-hosted GitLab domain
        // GIT_CREDENTIALS_ID = 'gitlab-token'
        // REGISTRY = "registry.${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}"

        // ----- DOCKER HUB -----
        // GIT_FQDN = 'github.com'  // Git provider (separate from registry)
        // GIT_CREDENTIALS_ID = 'github-token'
        // REGISTRY = "docker.io/${PROJECT_ORG}/${PROJECT_NAME}"

        // =========================================================================
    }

    stages {
        stage('SCM Skip') {
            agent { label 'amd64' }
            steps {
                // Requires the Jenkins SCM Skip plugin used for [skip ci] commits.
                scmSkip(deleteBuild: false, skipPattern: '.*\\[skip ci\\].*')
            }
        }

        stage('Setup') {
            agent { label 'amd64' }
            steps {
                script {
                    // Determine build type and version
                    if (env.TAG_NAME && env.TAG_NAME ==~ /^(\d{14}|[vV]?\d+\.\d+\.\d+)-beta$/) {
                        // Beta build (tag YYYYMMDDHHMMSS-beta or MAJOR.MINOR.PATCH-beta, optional v/V) - matches beta.yml
                        env.BUILD_TYPE = 'beta'
                        env.VERSION = env.TAG_NAME.replaceFirst('^[vV]', '')
                    } else if (env.TAG_NAME) {
                        if (!(env.TAG_NAME ==~ /^[vV]?\d+\.\d+\.\d+$/)) {
                            error("Unsupported release tag: ${env.TAG_NAME}")
                        }
                        // Release build (tag push) - matches release.yml
                        env.BUILD_TYPE = 'release'
                        env.VERSION = env.TAG_NAME.replaceFirst('^[vV]', '')
                    } else if (env.BRANCH_NAME == 'main') {
                        // Daily build - matches daily.yml
                        env.BUILD_TYPE = 'daily'
                        env.VERSION = sh(script: 'date -u +"%Y%m%d%H%M%S"', returnStdout: true).trim()
                    } else {
                        // Other branches - dev build
                        env.BUILD_TYPE = 'dev'
                        env.VERSION = sh(script: 'date -u +"%Y%m%d%H%M%S"', returnStdout: true).trim() + '-dev'
                    }
                    env.COMMIT_ID = sh(script: 'git rev-parse --short HEAD', returnStdout: true).trim()
                    env.BUILD_EPOCH = sh(script: 'date -u +%s', returnStdout: true).trim()
                    env.BUILD_DATE = sh(script: "date -u -d @${env.BUILD_EPOCH} +'%Y-%m-%dT%H:%M:%SZ'", returnStdout: true).trim()
                    // OFFICIAL_SITE (optional): site.txt wins; otherwise use Jenkins credentials or leave empty
                    // Never guess or assume - must be explicitly defined by user
                    env.OFFICIAL_SITE = sh(script: '[ -f site.txt ] && cat site.txt || echo "${OFFICIAL_SITE:-}"', returnStdout: true).trim()
                    env.LDFLAGS = "-s -w -X 'main.Version=${env.VERSION}' -X 'main.CommitID=${env.COMMIT_ID}' -X 'main.BuildEpoch=${env.BUILD_EPOCH}' -X 'main.OfficialSite=${env.OFFICIAL_SITE}'"
                    env.HAS_CLI = sh(script: '[ -d src/client ] && echo true || echo false', returnStdout: true).trim()
                    env.HAS_AGENT = sh(script: '[ -d src/agent ] && echo true || echo false', returnStdout: true).trim()
                }
                sh 'mkdir -p ${BINDIR} ${RELDIR} ${GO_CACHE} ${GO_BUILD} ${PROJECT_TMP_DIR}/runs && chmod 0700 ${PROJECT_TMP_DIR} ${PROJECT_TMP_DIR}/runs'
                echo "Build type: ${BUILD_TYPE}, Version: ${VERSION}"
            }
        }

        stage('Build Server') {
            parallel {
                // Linux
                stage('Linux AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d '${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX'); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-linux-amd64 ./src"
                        '''
                    }
                }
                stage('Linux ARM64') {
                    agent { label 'arm64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d ${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-linux-arm64 ./src"
                        '''
                    }
                }
                // Darwin (macOS)
                stage('Darwin AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d ${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-darwin-amd64 ./src"
                        '''
                    }
                }
                stage('Darwin ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d ${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-darwin-arm64 ./src"
                        '''
                    }
                }
                // Windows
                stage('Windows AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d ${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-windows-amd64.exe ./src"
                        '''
                    }
                }
                stage('Windows ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d ${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-windows-arm64.exe ./src"
                        '''
                    }
                }
                // FreeBSD
                stage('FreeBSD AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d ${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-freebsd-amd64 ./src"
                        '''
                    }
                }
                stage('FreeBSD ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                sh -c "set -eu; mkdir -p ${PROJECT_TMP_DIR}/runs; API_RUN=\$(mktemp -d ${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-XXXXXX); trap 'rm -r -- \"\$API_RUN\"' EXIT; mkdir -m 700 \"\$API_RUN/generated-api\"; export TMPDIR=\"\$API_RUN\"; env -u GOOS -u GOARCH go run ./src/swagger/generate --output-dir \"\$API_RUN/generated-api\"; if ! cmp src/swagger/openapi.json \"\$API_RUN/generated-api/openapi.json\" || ! cmp src/graphql/schema.graphql \"\$API_RUN/generated-api/schema.graphql\"; then echo \"API snapshot candidates retained at \$API_RUN/generated-api\"; trap - EXIT; exit 1; fi; go build -buildvcs=false -trimpath -ldflags \"${LDFLAGS}\" -o ${BINDIR}/${PROJECT_NAME}-freebsd-arm64 ./src"
                        '''
                    }
                }
            }
        }

        // CLI builds - only if src/client/ exists (matches GitHub Actions)
        stage('Build CLI') {
            when {
                expression { env.HAS_CLI == 'true' }
            }
            parallel {
                stage('CLI Linux AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-linux-amd64 ./src/client
                        '''
                    }
                }
                stage('CLI Linux ARM64') {
                    agent { label 'arm64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-linux-arm64 ./src/client
                        '''
                    }
                }
                stage('CLI Darwin AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-darwin-amd64 ./src/client
                        '''
                    }
                }
                stage('CLI Darwin ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-darwin-arm64 ./src/client
                        '''
                    }
                }
                stage('CLI Windows AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-windows-amd64.exe ./src/client
                        '''
                    }
                }
                stage('CLI Windows ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-windows-arm64.exe ./src/client
                        '''
                    }
                }
                stage('CLI FreeBSD AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-freebsd-amd64 ./src/client
                        '''
                    }
                }
                stage('CLI FreeBSD ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-cli-freebsd-arm64 ./src/client
                        '''
                    }
                }
            }
        }

        // Agent builds - only if src/agent/ exists (matches GitHub Actions)
        stage('Build Agent') {
            when {
                expression { env.HAS_AGENT == 'true' }
            }
            parallel {
                stage('Agent Linux AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-linux-amd64 ./src/agent
                        '''
                    }
                }
                stage('Agent Linux ARM64') {
                    agent { label 'arm64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-linux-arm64 ./src/agent
                        '''
                    }
                }
                stage('Agent Darwin AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-darwin-amd64 ./src/agent
                        '''
                    }
                }
                stage('Agent Darwin ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-darwin-arm64 ./src/agent
                        '''
                    }
                }
                stage('Agent Windows AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-windows-amd64.exe ./src/agent
                        '''
                    }
                }
                stage('Agent Windows ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-windows-arm64.exe ./src/agent
                        '''
                    }
                }
                stage('Agent FreeBSD AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-freebsd-amd64 ./src/agent
                        '''
                    }
                }
                stage('Agent FreeBSD ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm -i \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                    -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINDIR}/${PROJECT_NAME}-agent-freebsd-arm64 ./src/agent
                        '''
                    }
                }
            }
        }

        stage('Lint') {
            agent { label 'amd64' }
            steps {
                sh '''
                    docker run --rm -i \\
                        --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \\n')" \\
                        -v ${WORKSPACE}:/app \\
                        -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \\
                        -v ${GO_BUILD}:/usr/local/share/go/cache \\
                        -e GOMODCACHE=/usr/local/share/go/pkg/mod \\
                        -e GOCACHE=/usr/local/share/go/cache \\
                        -w /app casjaysdev/go:latest sh -ec 'go vet ./... && staticcheck ./...'
                '''
            }
        }

        stage('Test') {
            agent { label 'amd64' }
            steps {
                sh '''
                    docker run --rm -i \
                        --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                        --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                            -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                        -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                        -v ${GO_BUILD}:/usr/local/share/go/cache \
                        -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                        -e GOCACHE=/usr/local/share/go/cache \
                        -e PROJECT_NAME="${PROJECT_NAME}" \
                        -e PROJECT_ORG="${PROJECT_ORG}" \
                        -e INTERNAL_NAME="${INTERNAL_NAME}" \
                        -e PROJECT_TMP_DIR="${PROJECT_TMP_DIR}" \
                        -w /app \
                        casjaysdev/go:latest sh <<'CONTAINER_SCRIPT'
                        set -eu
                        mkdir -p "$PROJECT_TMP_DIR/runs"
                        COVDIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/${INTERNAL_NAME}-XXXXXX")
                        export TMPDIR="$COVDIR"
                        trap 'rm -r -- "$COVDIR"' EXIT
                        mkdir "$COVDIR/data"
                        mkdir "$COVDIR/generated-api"
                        go run ./src/swagger/generate --output-dir "$COVDIR/generated-api"
                        if ! cmp src/swagger/openapi.json "$COVDIR/generated-api/openapi.json" || ! cmp src/graphql/schema.graphql "$COVDIR/generated-api/schema.graphql"; then
                            echo "API snapshot candidates retained at $COVDIR/generated-api"
                            trap - EXIT
                            exit 1
                        fi
                        go test -timeout 30m -cover ./... -args -test.gocoverdir="$COVDIR/data"
                        go tool covdata textfmt -i="$COVDIR/data" -o="$COVDIR/coverage.out"
                        COVERAGE=$(go tool cover -func="$COVDIR/coverage.out" | awk '/^total:/ {gsub("%","",$3); print int($3)}')
                        echo "Coverage: $COVERAGE%"
                        test "$COVERAGE" -ge 60
CONTAINER_SCRIPT
                '''
            }
        }

        // Security - matches ci.yml secret, workflow policy, vulnerability, and image scans.
        stage('Security') {
            parallel {
                stage('Secret scan') {
                    agent { label 'amd64' }
                    steps {
                        script {
                            env.SCAN_FULL = (currentBuild.getBuildCauses('hudson.triggers.TimerTrigger$TimerTriggerCause') || currentBuild.getBuildCauses('hudson.model.Cause$UserIdCause')) ? 'true' : 'false'
                        }
                        sh '''
                            if [ "${SCAN_FULL}" = true ] || ! git rev-parse -q --verify HEAD~1 >/dev/null 2>&1; then
                                SCAN_ARGS="--results=verified"
                            else
                                SCAN_ARGS="--since-commit HEAD~1 --results=verified,unknown"
                            fi
                            docker run --rm \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                -v ${WORKSPACE}:/repo -w /repo \
                                trufflesecurity/trufflehog@sha256:9c7a8325d43a4af2960d3f21d61a08981d8a1bf0542e007efa2e47097e386452 \
                                git file://. ${SCAN_ARGS} --exclude-paths=.github/trufflehog-exclude.txt --fail
                        '''
                    }
                }
                stage('Workflow policy') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            bad=$(grep -RnE '^[[:space:]]*uses:' .github/ .gitea/ .forgejo/ 2>/dev/null | grep -vE '@[0-9a-f]{40}([[:space:]]|$)' || true)
                            bad_images=$(grep -nE 'docker:cli|docker:dind|release-cli|trufflesecurity/trufflehog|aquasec/trivy|^FROM[[:space:]]+docker:' .gitlab-ci.yml Jenkinsfile tests/Dockerfile.image | grep -v '@sha256:' || true)
                            if [ -n "$bad$bad_images" ]; then
                                [ -z "$bad" ] || { echo "unpinned actions found:"; echo "$bad"; }
                                [ -z "$bad_images" ] || { echo "unpinned CI images found:"; echo "$bad_images"; }
                                exit 1
                            fi
                        '''
                    }
                }
                stage('Vulnerability scan') {
                    when { expression { fileExists('go.sum') } }
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker run --rm \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                --user "$(id -u):$(id -g)" \
                                -v ${WORKSPACE}:/app \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app casjaysdev/go:latest govulncheck ./...
                        '''
                    }
                }
                stage('Image scan') {
                    when { expression { fileExists('docker/Dockerfile') } }
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            docker build -t local/scan-target:ci -f docker/Dockerfile .
                            docker run --rm \
                                --name "${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                                -v /var/run/docker.sock:/var/run/docker.sock \
                                aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36 \
                                image --exit-code 1 --severity CRITICAL,HIGH local/scan-target:ci
                        '''
                    }
                    post {
                        always {
                            sh 'docker rmi local/scan-target:ci || true'
                        }
                    }
                }
            }
        }

        // Stable Release - matches release.yml (tag push only)
        stage('Release: Stable') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE == 'release' }
            }
            steps {
                sh '''
                    echo "${VERSION}" > ${RELDIR}/version.txt

                    for f in ${BINDIR}/${PROJECT_NAME}-*; do
                        [ -f "$f" ] || continue
                        cp "$f" ${RELDIR}/
                    done

                    tar --exclude='.git' --exclude='.github' --exclude='.gitea' \
                        --exclude='.forgejo' --exclude='binaries' --exclude='releases' \
                        --exclude='*.tar.gz' \
                        -czf ${RELDIR}/${PROJECT_NAME}-${VERSION}-source.tar.gz .
                '''
                sh 'mkdir -p "${ARCHIVE_DIR}" && cp -a "${RELDIR}/." "${ARCHIVE_DIR}/"'
                archiveArtifacts artifacts: "${ARCHIVE_DIR}/*", fingerprint: true
            }
        }

        // Beta Release - matches beta.yml (*-beta tag only)
        stage('Release: Beta') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE == 'beta' }
            }
            steps {
                sh '''
                    echo "${VERSION}" > ${RELDIR}/version.txt

                    for f in ${BINDIR}/${PROJECT_NAME}-*; do
                        [ -f "$f" ] || continue
                        cp "$f" ${RELDIR}/
                    done
                '''
                sh 'mkdir -p "${ARCHIVE_DIR}" && cp -a "${RELDIR}/." "${ARCHIVE_DIR}/"'
                archiveArtifacts artifacts: "${ARCHIVE_DIR}/*", fingerprint: true
            }
        }

        // Daily Release - matches daily.yml (main + scheduled)
        stage('Release: Daily') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE == 'daily' }
            }
            steps {
                sh '''
                    echo "${VERSION}" > ${RELDIR}/version.txt

                    for f in ${BINDIR}/${PROJECT_NAME}-*; do
                        [ -f "$f" ] || continue
                        cp "$f" ${RELDIR}/
                    done
                '''
                sh 'mkdir -p "${ARCHIVE_DIR}" && cp -a "${RELDIR}/." "${ARCHIVE_DIR}/"'
                archiveArtifacts artifacts: "${ARCHIVE_DIR}/*", fingerprint: true
            }
        }

        // Docker - matches docker.yml (main, version and beta tags)
        stage('Docker') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE in ['daily', 'release', 'beta'] }
            }
            steps {
                script {
                    def tags = "-t ${REGISTRY}:${COMMIT_ID}"

                    if (env.BUILD_TYPE == 'release') {
                        // Release tag - version, latest, YYMM
                        def yymm = new Date().format('yyMM')
                        tags += " -t ${REGISTRY}:${VERSION}"
                        tags += " -t ${REGISTRY}:latest"
                        tags += " -t ${REGISTRY}:${yymm}"
                    } else if (env.BUILD_TYPE == 'beta') {
                        // *-beta tag - beta
                        tags += " -t ${REGISTRY}:beta"
                    }

                    // Login to container registry
                    // Works with: ghcr.io, registry.gitlab.com, gitea/forgejo, docker.io
                    withCredentials([string(credentialsId: env.GIT_CREDENTIALS_ID, variable: 'GIT_TOKEN')]) {
                        sh """
                            echo "\${GIT_TOKEN}" | docker login ${REGISTRY.split('/')[0]} -u ${PROJECT_ORG} --password-stdin
                        """
                    }

                    // Build multi-arch with OCI labels and manifest annotations
                    sh """
                        docker buildx create --name ${PROJECT_NAME}-builder --use 2>/dev/null || docker buildx use ${PROJECT_NAME}-builder
                        docker buildx build \
                            -f docker/Dockerfile \
                            --platform linux/amd64,linux/arm64 \
                            --build-arg VERSION="${VERSION}" \
                            --build-arg COMMIT_ID="${COMMIT_ID}" \
                            --build-arg BUILD_DATE="${BUILD_DATE}" \
                            --build-arg BUILD_EPOCH="${BUILD_EPOCH}" \
                            --build-arg OFFICIAL_SITE="${OFFICIAL_SITE}" \
                            --label "org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.title=${PROJECT_NAME}" \
                            --label "org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --label "org.opencontainers.image.description=${PROJECT_NAME} - standard image (alpine)" \
                            --label "org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --label "org.opencontainers.image.version=${VERSION}" \
                            --label "org.opencontainers.image.created=${BUILD_DATE}" \
                            --label "org.opencontainers.image.revision=${COMMIT_ID}" \
                            --label "org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --label "org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --label "org.opencontainers.image.documentation=${DOCS_URL}" \
                            --annotation "manifest:org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.title=${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.description=${PROJECT_NAME} - standard image (alpine)" \
                            --annotation "manifest:org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --annotation "manifest:org.opencontainers.image.version=${VERSION}" \
                            --annotation "manifest:org.opencontainers.image.created=${BUILD_DATE}" \
                            --annotation "manifest:org.opencontainers.image.revision=${COMMIT_ID}" \
                            --annotation "manifest:org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.documentation=${DOCS_URL}" \
                            ${tags} \
                            --push \
                            .
                        docker pull "${REGISTRY}:${COMMIT_ID}"
                        docker build -f tests/Dockerfile.image -t wthr-image-test .
                        docker run --rm --network host \
                            --name "${PROJECT_NAME}-\$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                            -v /var/run/docker.sock:/var/run/docker.sock \
                            --user "$(id -u):$(id -g)" \
                            -v ${WORKSPACE}:/app:ro \
                            -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                            -w /app -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                            wthr-image-test bash tests/image.sh \
                            "${REGISTRY}:${COMMIT_ID}"
                    """
                    if (env.DOCKER_USERNAME) {
                        withCredentials([string(credentialsId: 'DOCKER_TOKEN', variable: 'DOCKER_TOKEN')]) {
                            sh """
                                printf '%s' "\$DOCKER_TOKEN" | docker login "\${DOCKER_REGISTRY:-docker.io}" -u "\$DOCKER_USERNAME" --password-stdin
                                DEST="\$(printf '%s' "\${DOCKER_REGISTRY:-docker.io}/\${DOCKER_ORG:-\$DOCKER_USERNAME}/${INTERNAL_NAME}" | tr '[:upper:]' '[:lower:]')"
                                for ref in ${tags}; do [ "\$ref" = -t ] || docker buildx imagetools create -t "\$DEST:\${ref##*:}" "\$ref"; done
                            """
                        }
                    }
                }
            }
        }

        // Docker All-in-One - matches docker-aio.yml (main, version and beta tags)
        // AIO uses same repo with -aio tag suffix: {repo}:{tag}-aio
        stage('Docker AIO') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE in ['daily', 'release', 'beta'] }
            }
            steps {
                script {
                    def tags = "-t ${REGISTRY}:${COMMIT_ID}-aio"

                    if (env.BUILD_TYPE == 'release') {
                        // Release tag - version, latest, YYMM
                        def yymm = new Date().format('yyMM')
                        tags += " -t ${REGISTRY}:${VERSION}-aio"
                        tags += " -t ${REGISTRY}:latest-aio"
                        tags += " -t ${REGISTRY}:${yymm}-aio"
                    } else if (env.BUILD_TYPE == 'beta') {
                        // *-beta tag - beta
                        tags += " -t ${REGISTRY}:beta-aio"
                    } else {
                        // Other refs use the commit tag; no Dockerfile.dev.aio exists
                    }

                    // Login to container registry
                    withCredentials([string(credentialsId: env.GIT_CREDENTIALS_ID, variable: 'GIT_TOKEN')]) {
                        sh """
                            echo "\${GIT_TOKEN}" | docker login ${REGISTRY.split('/')[0]} -u ${PROJECT_ORG} --password-stdin
                        """
                    }

                    // Build multi-arch all-in-one with OCI labels and manifest annotations
                    sh """
                        docker buildx create --name ${PROJECT_NAME}-builder --use 2>/dev/null || docker buildx use ${PROJECT_NAME}-builder
                        docker buildx build \
                            -f docker/Dockerfile.aio \
                            --platform linux/amd64,linux/arm64 \
                            --build-arg VERSION="${VERSION}" \
                            --build-arg COMMIT_ID="${COMMIT_ID}" \
                            --build-arg BUILD_DATE="${BUILD_DATE}" \
                            --build-arg BUILD_EPOCH="${BUILD_EPOCH}" \
                            --build-arg OFFICIAL_SITE="${OFFICIAL_SITE}" \
                            --label "org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.title=${PROJECT_NAME}-aio" \
                            --label "org.opencontainers.image.description=${PROJECT_NAME} - all-in-one (debian + postgresql + valkey + tor)" \
                            --label "org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --label "org.opencontainers.image.version=${VERSION}" \
                            --label "org.opencontainers.image.created=${BUILD_DATE}" \
                            --label "org.opencontainers.image.revision=${COMMIT_ID}" \
                            --label "org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --label "org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --label "org.opencontainers.image.documentation=${DOCS_URL}" \
                            --annotation "manifest:org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.title=${PROJECT_NAME}-aio" \
                            --annotation "manifest:org.opencontainers.image.description=${PROJECT_NAME} - all-in-one (debian + postgresql + valkey + tor)" \
                            --annotation "manifest:org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --annotation "manifest:org.opencontainers.image.version=${VERSION}" \
                            --annotation "manifest:org.opencontainers.image.created=${BUILD_DATE}" \
                            --annotation "manifest:org.opencontainers.image.revision=${COMMIT_ID}" \
                            --annotation "manifest:org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.documentation=${DOCS_URL}" \
                            ${tags} \
                            --push \
                            .
                        docker pull "${REGISTRY}:${COMMIT_ID}-aio"
                        docker build -f tests/Dockerfile.image -t wthr-image-test .
                        docker run --rm --network host \
                            --name "${PROJECT_NAME}-\$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                            -v /var/run/docker.sock:/var/run/docker.sock \
                            --user "$(id -u):$(id -g)" \
                            -v ${WORKSPACE}:/app:ro \
                            -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                            -w /app -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                            wthr-image-test bash tests/image.sh \
                            "${REGISTRY}:${COMMIT_ID}-aio"
                    """
                    if (env.DOCKER_USERNAME) {
                        withCredentials([string(credentialsId: 'DOCKER_TOKEN', variable: 'DOCKER_TOKEN')]) {
                            sh """
                                printf '%s' "\$DOCKER_TOKEN" | docker login "\${DOCKER_REGISTRY:-docker.io}" -u "\$DOCKER_USERNAME" --password-stdin
                                DEST="\$(printf '%s' "\${DOCKER_REGISTRY:-docker.io}/\${DOCKER_ORG:-\$DOCKER_USERNAME}/${INTERNAL_NAME}" | tr '[:upper:]' '[:lower:]')"
                                for ref in ${tags}; do [ "\$ref" = -t ] || docker buildx imagetools create -t "\$DEST:\${ref##*:}" "\$ref"; done
                            """
                        }
                    }
                }
            }
        }

        // Dedicated development image build; it never tags the standard Dockerfile as :devel.
        stage('Docker Devel') {
            agent { label 'amd64' }
            when {
                branch 'main'
            }
            steps {
                script {
                    withCredentials([string(credentialsId: env.GIT_CREDENTIALS_ID, variable: 'GIT_TOKEN')]) {
                        sh """
                            echo "\${GIT_TOKEN}" | docker login ${REGISTRY.split('/')[0]} -u ${PROJECT_ORG} --password-stdin
                        """
                    }
                    sh """
                        docker buildx create --name ${PROJECT_NAME}-builder --use 2>/dev/null || docker buildx use ${PROJECT_NAME}-builder
                        docker buildx build \
                            -f docker/Dockerfile.dev \
                            --platform linux/amd64,linux/arm64 \
                            --build-arg VERSION="${COMMIT_ID}" \
                            --build-arg COMMIT_ID="${COMMIT_ID}" \
                            --build-arg BUILD_DATE="${BUILD_DATE}" \
                            --build-arg BUILD_EPOCH="${BUILD_EPOCH}" \
                            --build-arg OFFICIAL_SITE="${OFFICIAL_SITE}" \
                            --label "org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.title=${PROJECT_NAME}-devel" \
                            --label "org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --label "org.opencontainers.image.description=${PROJECT_NAME} - development image (alpine, debug mode)" \
                            --label "org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --label "org.opencontainers.image.version=${COMMIT_ID}" \
                            --label "org.opencontainers.image.created=${BUILD_DATE}" \
                            --label "org.opencontainers.image.revision=${COMMIT_ID}" \
                            --label "org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --label "org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --label "org.opencontainers.image.documentation=${DOCS_URL}" \
                            --annotation "manifest:org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.title=${PROJECT_NAME}-devel" \
                            --annotation "manifest:org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.description=${PROJECT_NAME} - development image (alpine, debug mode)" \
                            --annotation "manifest:org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --annotation "manifest:org.opencontainers.image.version=${COMMIT_ID}" \
                            --annotation "manifest:org.opencontainers.image.created=${BUILD_DATE}" \
                            --annotation "manifest:org.opencontainers.image.revision=${COMMIT_ID}" \
                            --annotation "manifest:org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --annotation "manifest:org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --annotation "manifest:org.opencontainers.image.documentation=${DOCS_URL}" \
                            -t ${REGISTRY}:devel \
                            --push \
                            .
                        docker pull "${REGISTRY}:devel"
                        docker build -f tests/Dockerfile.image -t wthr-image-test .
                        docker run --rm --network host \
                            --name "${PROJECT_NAME}-\$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
                            -v /var/run/docker.sock:/var/run/docker.sock \
                            --user "$(id -u):$(id -g)" \
                            -v ${WORKSPACE}:/app:ro \
                            -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                            -w /app -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                            wthr-image-test bash tests/image.sh \
                            "${REGISTRY}:devel"
                    """
                    if (env.DOCKER_USERNAME) {
                        withCredentials([string(credentialsId: 'DOCKER_TOKEN', variable: 'DOCKER_TOKEN')]) {
                            sh """
                                printf '%s' "\$DOCKER_TOKEN" | docker login "\${DOCKER_REGISTRY:-docker.io}" -u "\$DOCKER_USERNAME" --password-stdin
                                DEST="\$(printf '%s' "\${DOCKER_REGISTRY:-docker.io}/\${DOCKER_ORG:-\$DOCKER_USERNAME}/${INTERNAL_NAME}" | tr '[:upper:]' '[:lower:]')"
                                for ref in ${REGISTRY}:devel; do [ "\$ref" = -t ] || docker buildx imagetools create -t "\$DEST:\${ref##*:}" "\$ref"; done
                            """
                        }
                    }
                }
            }
        }
    }

    post {
        always {
            cleanWs()
        }
    }
}
