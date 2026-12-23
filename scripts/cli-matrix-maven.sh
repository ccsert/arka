#!/usr/bin/env bash
# Sourced from the Maven fixture directory before creating any repositories.
prepare_maven_plugins() (
  unset ARKA_URL ARKA_MATRIX_USER ARKA_MATRIX_PASSWORD MATRIX_MVN_USER MATRIX_MVN_TOKEN
  local attempt rc
  local transient='from/to matrix-central .*(terminated the handshake|timed out|connection reset|status code: (429|50[0234]))'
  for attempt in 1 2 3; do
    printf 'Maven: preparing build plugins (attempt %s/3)\n' "$attempt"
    # No deploy goal, server credentials or Arka endpoint in this invocation.
    if mvn -B -ntp -U -s "$PWD/settings.xml" "-Dmaven.repo.local=$PWD/local" -DskipTests \
        install org.apache.maven.plugins:maven-deploy-plugin:3.1.4:help \
        org.apache.maven.plugins:maven-dependency-plugin:3.8.1:help >plugins.log 2>&1; then
      return 0
    else
      rc=$?
    fi
    cat plugins.log >&2
    if [[ $attempt == 3 ]] || ! grep -Eiq "$transient" plugins.log; then
      return "$rc"
    fi
    sleep "$attempt"
  done
)
