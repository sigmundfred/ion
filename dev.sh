#!/usr/bin/env bash
# Lance l'environnement de développement d'Ion, un terminal par service, depuis la racine.
#
#   ./dev.sh            core + interface web + moniteur série du dongle Zigbee + Tuya + Bbox + Deco + Sonos + Fire TV + ESPHome + Météo + Caméras
#   ./dev.sh sim        core + interface web + simulateur (sans dongle) + Tuya + Bbox + Deco + Sonos + Fire TV + ESPHome + Météo + Caméras
#   ./dev.sh -1 [sim]   pareil, mais tout dans la fenêtre courante : journaux préfixés par service, copiés dans
#                       .dev/logs/<service>.log ; Ctrl-C arrête tout (le moniteur du dongle reste à part :
#                       ./dev.sh dongle dans une autre fenêtre). ION_UNE_FENETRE=1 dans dev.env en fait le défaut.
#
# Le terminal Tuya n'est ouvert que si TUYA_ACCESS_ID et TUYA_ACCESS_SECRET sont dans dev.env,
# celui de la Bbox que si BBOX_URL ou BBOX_PASSWORD y est. Sonos, ESPHome, Météo et Caméras sont lancés sauf si
# SONOS=off, ESPHOME=off, METEO=off ou CAMERA=off.
# Le terminal Fire TV n'est ouvert que si FIRETV_HOSTS est dans dev.env, celui des Deco que si
# DECO_PASSWORD y est. Z-Wave : ZWAVE_DEVICE ouvre Z-Wave JS Server et le connecteur, ZWAVE_URL seul
# le connecteur (serveur lancé ailleurs).
#
# Chaque terminal exécute l'une de ces commandes, utilisables aussi à la main :
#
#   ./dev.sh core       compile puis lance le core (avec InfluxDB si dev.env le configure)
#   ./dev.sh front      interface web (npm install au premier lancement), http://localhost:5173
#   ./dev.sh dongle     moniteur série du dongle (relance après un reflash)
#   ./dev.sh simu       connecteur simulé
#   ./dev.sh tuya       connecteur Tuya / Smart Life (attend que le core soit prêt)
#   ./dev.sh bbox       supervision de la Bbox (attend que le core soit prêt)
#   ./dev.sh deco       routeurs TP-Link Deco (attend que le core soit prêt)
#   ./dev.sh sonos      enceintes Sonos du réseau local (attend que le core soit prêt)
#   ./dev.sh firetv     Fire TV Stick par ADB (attend que le core soit prêt)
#   ./dev.sh esphome    appareils ESPHome du réseau local (attend que le core soit prêt)
#   ./dev.sh meteo      objets météo, un par lieu (Open-Meteo, attend que le core soit prêt)
#   ./dev.sh camera     caméras RTSP/ONVIF, flux relayés sans transcodage (attend que le core soit prêt)
#   ./dev.sh zwavejs    Z-Wave JS Server sur la clé USB ZWAVE_DEVICE (npx, Node.js 20+)
#   ./dev.sh zwave      connecteur Z-Wave, relié à Z-Wave JS Server (attend que le core soit prêt)
#   ./dev.sh agent      supervision de cette machine : CPU, mémoire, disques (attend que le core soit prêt)
#   ./dev.sh wireguard  serveur WireGuard, simulé sauf si WG_CONFIG est dans dev.env (attend que le core soit prêt)
#   ./dev.sh status     ce qui tourne déjà
#   ./dev.sh stop       arrête tout ce que dev.sh a lancé et ferme les fenêtres/onglets qu'il a ouverts,
#                       sauf celle d'où la commande est tapée
#   ./dev.sh stop-only  arrête tout sans fermer les fenêtres
#
# Relancer un service arrête d'abord l'instance que dev.sh avait lancée (fichiers .dev/*.pid).
# Si un port est pris par un autre programme (core lancé à la main, autre Vite…), le service
# refuse de démarrer et dit lequel.
#
# Réglages locaux dans dev.env (non versionné, voir dev.env.example).
# Sur macOS, iTerm ouvre une fenêtre à un onglet par service si le script y est lancé, sinon Terminal
# ouvre une fenêtre par service. Ailleurs, tmux ouvre une session à un volet par service.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"
if [ -f dev.env ]; then set -a; . ./dev.env; set +a; fi
# Repli pour un dev.env d'avant le renommage Cocoon → Ion : chaque COCOON_X sert de ION_X si ION_X n'est pas défini.
for old_var in $(compgen -v COCOON_ || true); do
	new_var="ION_${old_var#COCOON_}"
	[ -n "${!new_var+x}" ] || export "$new_var=${!old_var}"
	echo "dev.env : $old_var est l'ancien nom, renommez-le $new_var." >&2
done

DONGLE_DIR="${ION_DONGLE_DIR:-$ROOT/../EXTL_THERM_GW/athome-gw-zigbee}"

RUN="$ROOT/.dev"
SERVICES="core front dongle simu tuya bbox deco sonos firetv esphome meteo camera zwavejs zwave agent wireguard"
# Fenêtres et onglets ouverts par dev.sh, une ligne chacun :
#   terminal <id de fenêtre> <tty>   (Terminal.app)
#   iterm <id unique de session> <tty>   (iTerm)
TERMS="$RUN/terminals"
LOGS="$RUN/logs"
ONE="${ION_UNE_FENETRE:-0}"

title() { [ -t 1 ] || return 0; printf '\033]0;%s\007' "Ion · $1"; }

# Motif reconnaissant chaque service dans `ps`, avant et après son exec.
pattern() {
	case $1 in
		core) echo 'dev\.sh core|bin/ion -debug' ;;
		front) echo 'dev\.sh front|npm|node|vite' ;;
		dongle) echo 'dev\.sh dongle' ;;
		simu) echo 'dev\.sh simu|bin/ion-sim' ;;
		tuya) echo 'dev\.sh tuya|bin/ion-tuya' ;;
		bbox) echo 'dev\.sh bbox|bin/ion-bbox' ;;
		deco) echo 'dev\.sh deco|bin/ion-deco' ;;
		sonos) echo 'dev\.sh sonos|bin/ion-sonos' ;;
		firetv) echo 'dev\.sh firetv|bin/ion-firetv' ;;
		esphome) echo 'dev\.sh esphome|bin/ion-esphome' ;;
		zwavejs) echo 'dev\.sh zwavejs|zwave-server|@zwave-js/server' ;;
		zwave) echo 'dev\.sh zwave$|bin/ion-zwave' ;;
		meteo) echo 'dev\.sh meteo|bin/ion-meteo' ;;
		camera) echo 'dev\.sh camera|bin/ion-camera' ;;
		agent) echo 'dev\.sh agent|bin/ion-agent' ;;
		wireguard) echo 'dev\.sh wireguard|bin/ion-wireguard' ;;
	esac
}

# running NAME : affiche "pid pgid" si l'instance lancée par dev.sh tourne encore.
running() {
	local f="$RUN/$1.pid" pid pgid cmd
	[ -f "$f" ] || return 1
	read -r pid pgid <"$f" || return 1
	[ "$pid" != "$$" ] || return 1
	cmd=$(ps -o command= -p "$pid" 2>/dev/null) || return 1
	echo "$cmd" | grep -Eq "$(pattern "$1")" || return 1
	echo "$pid $pgid"
}

mypgid() { ps -o pgid= -p $$ | tr -d ' '; }

# stop NAME : arrête l'instance lancée par dev.sh (tout son groupe : npm, vite, pio…).
stop() {
	local info pid pgid i
	info=$(running "$1") || { rm -f "$RUN/$1.pid"; return 0; }
	read -r pid pgid <<<"$info"
	echo "Arrêt de $1 (pid $pid)."
	if [ -n "$pgid" ] && [ "$pgid" -gt 1 ] && [ "$pgid" != "$(mypgid)" ]; then
		kill -TERM -- "-$pgid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
	else
		kill -TERM "$pid" 2>/dev/null || true
	fi
	for i in $(seq 50); do kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
	kill -KILL "$pid" 2>/dev/null || true
	rm -f "$RUN/$1.pid"
}

# claim NAME : arrête l'ancienne instance de ce service puis enregistre celle-ci.
claim() {
	stop "$1"
	mkdir -p "$RUN"
	echo "$$ $(mypgid)" >"$RUN/$1.pid"
}

# need_port PORT NAME : refuse de démarrer si un autre programme écoute déjà sur PORT.
need_port() {
	command -v lsof >/dev/null 2>&1 || return 0
	local i p
	for i in $(seq 30); do
		p=$(lsof -nP -iTCP:"$1" -sTCP:LISTEN -t 2>/dev/null | head -1 || true)
		[ -z "$p" ] && return 0
		sleep 0.1
	done
	echo "Le port $1 est déjà pris par : $(ps -o pid=,command= -p "$p")" >&2
	echo "Arrêtez ce programme (kill $p) puis relancez ./dev.sh $2." >&2
	exit 1
}

run_core() {
	title core
	claim core
	need_port 8080 core
	need_port 1883 core
	go build -o bin/ ./cmd/...
	[ -n "${ION_INFLUX_URL:-}" ] && echo "Historique : $ION_INFLUX_URL" || echo "Historique désactivé (ION_INFLUX_URL vide)"
	# shellcheck disable=SC2086
	exec ./bin/ion -debug ${ION_CORE_ARGS:-}
}

run_front() {
	title interface
	claim front
	need_port 5173 front
	cd frontend
	[ -d node_modules ] || npm install
	export ION_CORE="${ION_CORE:-http://localhost:8080}"
	exec npm run dev
}

run_dongle() {
	title dongle
	if [ ! -d "$DONGLE_DIR" ]; then
		echo "Dossier du dongle introuvable : $DONGLE_DIR (réglez ION_DONGLE_DIR dans dev.env)" >&2
		exit 1
	fi
	claim dongle
	cd "$DONGLE_DIR"
	while true; do
		if pgrep -f 'device monitor' >/dev/null 2>&1; then
			echo "Un moniteur série tourne déjà ailleurs (pid $(pgrep -f 'device monitor' | tr '\n' ' ')) : fermez-le d'abord." >&2
			read -r -p "Entrée pour réessayer, Ctrl-C pour fermer. " _
			continue
		fi
		if make -n ugw_ion_monitor >/dev/null 2>&1; then
			make ugw_ion_monitor || true
		else
			pio device monitor -e ugw_ion || true
		fi
		echo
		read -r -p "Moniteur arrêté. Entrée pour le relancer, Ctrl-C pour fermer. " _
	done
}

run_sim() {
	title simulateur
	claim simu
	if pgrep -f 'bin/ion-sim' >/dev/null 2>&1; then
		echo "Un simulateur tourne déjà (pid $(pgrep -f 'bin/ion-sim' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	go build -o bin/ ./cmd/...
	# shellcheck disable=SC2086
	exec ./bin/ion-sim ${ION_SIM_ARGS:--motion-every 20s -button-every 45s}
}

# wait_core : attend que le broker du core écoute (1 min au plus).
wait_core() {
	local i
	for i in $(seq 120); do
		(exec 3<>/dev/tcp/127.0.0.1/1883) 2>/dev/null && return 0
		[ "$i" = 1 ] && echo "En attente du core (port 1883)…"
		sleep 0.5
	done
	echo "Le core ne répond pas sur 1883, lancement quand même." >&2
}

run_tuya() {
	title tuya
	claim tuya
	if [ -z "${TUYA_ACCESS_ID:-}" ] || [ -z "${TUYA_ACCESS_SECRET:-}" ]; then
		echo "TUYA_ACCESS_ID et TUYA_ACCESS_SECRET manquent dans dev.env (voir docs/tuya.md)." >&2
		exit 1
	fi
	if pgrep -f 'bin/ion-tuya' >/dev/null 2>&1; then
		echo "Un connecteur Tuya tourne déjà (pid $(pgrep -f 'bin/ion-tuya' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-tuya ${ION_TUYA_ARGS:-}
}

run_bbox() {
	title bbox
	claim bbox
	if pgrep -f 'bin/ion-bbox' >/dev/null 2>&1; then
		echo "Un connecteur Bbox tourne déjà (pid $(pgrep -f 'bin/ion-bbox' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	[ -n "${BBOX_PASSWORD:-}" ] || echo "BBOX_PASSWORD absent de dev.env : pas de liste des appareils ni de reboot (voir docs/bbox.md)."
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-bbox ${ION_BBOX_ARGS:-}
}

run_deco() {
	title deco
	claim deco
	if [ -z "${DECO_PASSWORD:-}" ]; then
		echo "DECO_PASSWORD manque dans dev.env : mot de passe propriétaire de l'application Deco (voir docs/deco.md)." >&2
		exit 1
	fi
	if pgrep -f 'bin/ion-deco' >/dev/null 2>&1; then
		echo "Un connecteur Deco tourne déjà (pid $(pgrep -f 'bin/ion-deco' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-deco ${ION_DECO_ARGS:-}
}

run_sonos() {
	title sonos
	claim sonos
	if pgrep -f 'bin/ion-sonos' >/dev/null 2>&1; then
		echo "Un connecteur Sonos tourne déjà (pid $(pgrep -f 'bin/ion-sonos' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	if [ -n "${SONOS_HOSTS:-}" ]; then
		echo "Enceintes données à la main : $SONOS_HOSTS"
	else
		echo "Recherche des enceintes par SSDP (sinon SONOS_HOSTS dans dev.env, voir docs/sonos.md)."
	fi
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-sonos ${ION_SONOS_ARGS:-}
}

run_firetv() {
	title firetv
	claim firetv
	if [ -z "${FIRETV_HOSTS:-}" ]; then
		echo "FIRETV_HOSTS manque dans dev.env : adresses IP des Fire TV (voir docs/firetv.md)." >&2
		exit 1
	fi
	if pgrep -f 'bin/ion-firetv' >/dev/null 2>&1; then
		echo "Un connecteur Fire TV tourne déjà (pid $(pgrep -f 'bin/ion-firetv' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	echo "Fire TV : $FIRETV_HOSTS (au premier lancement, acceptez « Autoriser le débogage USB » sur chaque TV)."
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-firetv ${ION_FIRETV_ARGS:-}
}

run_esphome() {
	title esphome
	claim esphome
	if pgrep -f 'bin/ion-esphome' >/dev/null 2>&1; then
		echo "Un connecteur ESPHome tourne déjà (pid $(pgrep -f 'bin/ion-esphome' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	echo "Recherche des appareils ESPHome par mDNS${ESPHOME_HOSTS:+, plus $ESPHOME_HOSTS} (voir docs/esphome.md)."
	[ -n "${ESPHOME_KEY:-}${ESPHOME_KEYS:-}" ] || echo "Aucune clé de chiffrement (ESPHOME_KEY / ESPHOME_KEYS) : seuls les appareils sans chiffrement seront joints."
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-esphome ${ION_ESPHOME_ARGS:-}
}

run_meteo() {
	title meteo
	claim meteo
	if pgrep -f 'bin/ion-meteo' >/dev/null 2>&1; then
		echo "Un connecteur météo tourne déjà (pid $(pgrep -f 'bin/ion-meteo' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	[ -n "${METEO_PLACES:-}" ] || [ -f "${METEO_STORE:-meteo-places.json}" ] ||
		echo "Aucun lieu : ajoutez-en depuis la page Connecteurs de l'interface, ou METEO_PLACES dans dev.env (voir docs/meteo.md)."
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-meteo ${ION_METEO_ARGS:-}
}

run_camera() {
	title caméras
	claim camera
	if pgrep -f 'bin/ion-camera' >/dev/null 2>&1; then
		echo "Un connecteur caméras tourne déjà (pid $(pgrep -f 'bin/ion-camera' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	local port="${CAMERA_HTTP:-:8091}"
	need_port "${port##*:}" camera
	[ -n "${CAMERAS:-}" ] || [ -f "${CAMERA_STORE:-camera-store.json}" ] ||
		echo "Aucune caméra : ajoutez-en depuis la page Connecteurs de l'interface (adresse ONVIF ou rtsp://), ou CAMERAS dans dev.env (voir docs/cameras.md)."
	command -v ffmpeg >/dev/null 2>&1 || echo "ffmpeg absent : seules les caméras qui ont une URL d'instantané (ONVIF) auront une image fixe (brew install ffmpeg)."
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-camera ${ION_CAMERA_ARGS:-}
}

run_zwavejs() {
	title zwavejs
	claim zwavejs
	if [ -z "${ZWAVE_DEVICE:-}" ]; then
		echo "Renseignez ZWAVE_DEVICE (port série de la clé Z-Wave, ex. /dev/cu.usbmodem1101) dans dev.env." >&2
		exit 1
	fi
	command -v npx >/dev/null || { echo "Node.js 20+ est nécessaire pour Z-Wave JS Server." >&2; exit 1; }
	need_port "${ZWAVE_JS_PORT:-3000}" zwavejs
	export ZWAVE_JS_DIR="${ZWAVE_JS_DIR:-$ROOT/zwave-js}"
	echo "Z-Wave JS Server sur $ZWAVE_DEVICE, port ${ZWAVE_JS_PORT:-3000} ; clés réseau et cache dans $ZWAVE_JS_DIR (à sauvegarder, voir docs/zwave.md)."
	exec npx --yes @zwave-js/server@3 "$ZWAVE_DEVICE" --config "$ROOT/examples/zwave-js/config.cjs" \
		--port "${ZWAVE_JS_PORT:-3000}" --disable-dns-sd
}

run_zwave() {
	title zwave
	claim zwave
	if pgrep -f 'bin/ion-zwave' >/dev/null 2>&1; then
		echo "Un connecteur Z-Wave tourne déjà (pid $(pgrep -f 'bin/ion-zwave' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	export ZWAVE_URL="${ZWAVE_URL:-ws://127.0.0.1:${ZWAVE_JS_PORT:-3000}}"
	echo "Z-Wave JS Server : $ZWAVE_URL (voir docs/zwave.md)."
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-zwave ${ION_ZWAVE_ARGS:-}
}

run_agent() {
	title agent
	claim agent
	if pgrep -f 'bin/ion-agent' >/dev/null 2>&1; then
		echo "Un agent tourne déjà (pid $(pgrep -f 'bin/ion-agent' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-agent ${ION_AGENT_ARGS:-}
}

run_wireguard() {
	title wireguard
	claim wireguard
	if pgrep -f 'bin/ion-wireguard' >/dev/null 2>&1; then
		echo "Un connecteur WireGuard tourne déjà (pid $(pgrep -f 'bin/ion-wireguard' | tr '\n' ' ')) : arrêtez-le d'abord." >&2
		exit 1
	fi
	local mode=()
	if [ -z "${WG_CONFIG:-}" ]; then
		echo "Serveur WireGuard simulé (configuration dans .dev/wireguard-sim). Pour un vrai serveur : WG_CONFIG dans dev.env (voir docs/wireguard.md)."
		mode=(-simulate -config "$RUN/wireguard-sim")
	fi
	go build -o bin/ ./cmd/...
	wait_core
	# shellcheck disable=SC2086
	exec ./bin/ion-wireguard "${mode[@]}" ${ION_WIREGUARD_ARGS:-}
}

# with_extras svc… : ajoute tuya, bbox, deco et firetv s'ils sont configurés dans dev.env, sonos, esphome,
# meteo et camera sauf si SONOS=off, ESPHOME=off, METEO=off ou CAMERA=off.
with_extras() {
	local extra=()
	if [ -n "${TUYA_ACCESS_ID:-}" ] && [ -n "${TUYA_ACCESS_SECRET:-}" ]; then
		extra+=(tuya)
	else
		echo "Tuya non lancé : renseignez TUYA_ACCESS_ID et TUYA_ACCESS_SECRET dans dev.env."
	fi
	if [ -n "${BBOX_URL:-}" ] || [ -n "${BBOX_PASSWORD:-}" ]; then
		extra+=(bbox)
	else
		echo "Bbox non lancée : renseignez BBOX_URL et BBOX_PASSWORD dans dev.env."
	fi
	if [ -n "${DECO_PASSWORD:-}" ]; then
		extra+=(deco)
	else
		echo "Deco non lancé : renseignez DECO_PASSWORD dans dev.env."
	fi
	if [ "${SONOS:-on}" != off ]; then
		extra+=(sonos)
	else
		echo "Sonos non lancé (SONOS=off dans dev.env)."
	fi
	if [ -n "${FIRETV_HOSTS:-}" ]; then
		extra+=(firetv)
	else
		echo "Fire TV non lancé : renseignez FIRETV_HOSTS dans dev.env."
	fi
	if [ "${ESPHOME:-on}" != off ]; then
		extra+=(esphome)
	else
		echo "ESPHome non lancé (ESPHOME=off dans dev.env)."
	fi
	if [ "${METEO:-on}" != off ]; then
		extra+=(meteo)
	else
		echo "Météo non lancée (METEO=off dans dev.env)."
	fi
	if [ "${AGENT:-on}" != off ]; then
		extra+=(agent)
	else
		echo "Agent non lancé (AGENT=off dans dev.env)."
	fi
	if [ -n "${WG_CONFIG:-}" ] || [ "${WIREGUARD:-off}" = sim ]; then
		extra+=(wireguard)
	else
		echo "WireGuard non lancé : WIREGUARD=sim dans dev.env pour un serveur simulé, ou WG_CONFIG pour un vrai."
	fi
	if [ "${CAMERA:-on}" != off ]; then
		extra+=(camera)
	else
		echo "Caméras non lancées (CAMERA=off dans dev.env)."
	fi
	if [ -n "${ZWAVE_DEVICE:-}" ]; then
		extra+=(zwavejs zwave)
	elif [ -n "${ZWAVE_URL:-}" ]; then
		extra+=(zwave)
	else
		echo "Z-Wave non lancé : renseignez ZWAVE_DEVICE (clé USB) ou ZWAVE_URL (Z-Wave JS Server) dans dev.env."
	fi
	open_terminals "$@" ${extra[@]+"${extra[@]}"}
}

# mytty : tty du terminal qui exécute cette commande (/dev/ttys003), « aucun » sinon.
mytty() {
	local t
	t=$(ps -o tty= -p $$ 2>/dev/null | tr -d ' ')
	case $t in "" | "?" | "??") echo aucun ;; /dev/*) echo "$t" ;; *) echo "/dev/$t" ;; esac
}

# close_terminals : ferme les fenêtres (Terminal) et onglets (iTerm) que dev.sh a ouverts et notés
# dans .dev/terminals, ou la session tmux « ion ». Une fenêtre n'est fermée que si son identifiant
# ET son tty correspondent à ce qui a été noté, et jamais celle qui exécute cette commande.
close_terminals() {
	local me kind id tt term=() iterm=()
	me=$(mytty)
	if [ -f "$TERMS" ]; then
		while read -r kind id tt; do
			[ -n "$id" ] && [ -n "$tt" ] && [ "$tt" != "$me" ] || continue
			case $kind in
				terminal) term+=("$id" "$tt") ;;
				iterm) iterm+=("$id") ;;
			esac
		done <"$TERMS"
		# Laisse aux shells le temps de reprendre la main après l'arrêt des services,
		# sinon Terminal ou iTerm demanderaient confirmation avant de fermer.
		[ ${#term[@]} -eq 0 ] && [ ${#iterm[@]} -eq 0 ] || sleep 0.5
		if [ ${#term[@]} -gt 0 ] && pgrep -xq Terminal; then
			osascript - "$me" "${term[@]}" <<'EOF' || true
on run argv
	set mine to item 1 of argv
	set n to 0
	tell application "Terminal"
		repeat with i from 2 to (count of argv) by 2
			try
				set w to window id ((item i of argv) as integer)
				set ttys to tty of every tab of w
				if (ttys contains (item (i + 1) of argv)) and not (ttys contains mine) then
					close w
					set n to n + 1
				end if
			end try
		end repeat
	end tell
	return "Terminal : " & n & " fenêtre(s) fermée(s)."
end run
EOF
		fi
		if [ ${#iterm[@]} -gt 0 ] && pgrep -xq iTerm2; then
			osascript - "$me" "${iterm[@]}" <<'EOF' || true
on run argv
	set mine to item 1 of argv
	set n to 0
	tell application "iTerm"
		repeat with i from 2 to count of argv
			set uid to item i of argv
			set found to false
			try
				repeat with w in windows
					repeat with t in tabs of w
						repeat with s in sessions of t
							if (unique id of s) is uid then
								if (tty of s) is not mine then
									close s
									set n to n + 1
								end if
								set found to true
								exit repeat
							end if
						end repeat
						if found then exit repeat
					end repeat
					if found then exit repeat
				end repeat
			end try
		end repeat
	end tell
	return "iTerm : " & n & " onglet(s) fermé(s)."
end run
EOF
		fi
		rm -f "$TERMS"
	fi
	# tmux : la session « ion » ouverte par dev.sh. Lancé depuis l'un de ses volets, on garde celui-ci.
	if command -v tmux >/dev/null 2>&1 && tmux has-session -t ion 2>/dev/null; then
		if [ -n "${TMUX:-}" ] && [ "$(tmux display-message -p '#S')" = ion ]; then
			tmux kill-pane -a -t "${TMUX_PANE:-}" 2>/dev/null || true
		else
			tmux kill-session -t ion 2>/dev/null || true
		fi
		echo "tmux : session ion fermée."
	fi
}

# run_here svc… : lance tous les services dans la fenêtre courante, en arrière-plan, chacun dans son
# propre groupe de processus (set -m) pour que ./dev.sh stop ou la relance d'un seul service ne touche
# pas les autres. Leurs sorties sont préfixées et copiées dans .dev/logs/. Ctrl-C arrête tout.
run_here() {
	local c i=0 colors=(32 36 33 35 34 31 92 96 93 95 94 91) col
	mkdir -p "$LOGS"
	set -m
	trap 'trap - INT TERM; echo; "$ROOT/dev.sh" stop-only; exit 0' INT TERM
	for c in "$@"; do
		if [ "$c" = dongle ]; then
			echo "Moniteur du dongle non lancé ici (il est interactif) : ./dev.sh dongle dans une autre fenêtre."
			continue
		fi
		col=${colors[$((i % ${#colors[@]}))]}
		i=$((i + 1))
		"$ROOT/dev.sh" "$c" </dev/null 2>&1 | tee "$LOGS/$c.log" | prefix "$c" "$col" &
	done
	echo "Services lancés ici, journaux dans .dev/logs/. Ctrl-C (ou ./dev.sh stop ailleurs) pour tout arrêter."
	# stderr du lanceur fermé : évite les « Terminated » de bash à l'arrêt (les services ont le leur).
	exec 2>/dev/null
	wait || true
}

# prefix NOM COULEUR : préfixe chaque ligne par le nom du service (en couleur si la sortie est un terminal).
prefix() {
	local p l
	if [ -t 1 ]; then p=$(printf '\033[%sm%-9s\033[0m│ ' "$2" "$1"); else p=$(printf '%-9s| ' "$1"); fi
	while IFS= read -r l || [ -n "$l" ]; do printf '%s%s\n' "$p" "$l"; done
}

# open_terminals svc… : ouvre un terminal par commande, dans $ROOT (ou tout ici avec -1).
open_terminals() {
	if [ "$ONE" = 1 ]; then run_here "$@"; return; fi
	local cmds=() c
	for c in "$@"; do cmds+=("cd $(printf %q "$ROOT") && ./dev.sh $c"); done

	if [ "$(uname)" = Darwin ]; then
		mkdir -p "$RUN"
		if [ "${TERM_PROGRAM:-}" = iTerm.app ]; then
			osascript - "${cmds[@]}" >>"$TERMS" <<'EOF'
on run argv
	tell application "iTerm"
		activate
		set out to ""
		set w to (create window with default profile)
		set s to current session of w
		tell s to write text (item 1 of argv)
		set out to out & "iterm " & (unique id of s) & " " & (tty of s) & linefeed
		repeat with i from 2 to count of argv
			tell w to set t to (create tab with default profile)
			set s to current session of t
			tell s to write text (item i of argv)
			set out to out & "iterm " & (unique id of s) & " " & (tty of s) & linefeed
		end repeat
		return out
	end tell
end run
EOF
		else
			osascript - "${cmds[@]}" >>"$TERMS" <<'EOF'
on run argv
	tell application "Terminal"
		activate
		set out to ""
		repeat with c in argv
			set t to do script (c as text)
			set tt to tty of t
			repeat with w in windows
				try
					if (tty of every tab of w) contains tt then
						set out to out & "terminal " & (id of w) & " " & tt & linefeed
						exit repeat
					end if
				end try
			end repeat
		end repeat
		return out
	end tell
end run
EOF
		fi
	elif command -v tmux >/dev/null 2>&1; then
		local s=ion
		tmux kill-session -t "$s" 2>/dev/null || true
		tmux new-session -d -s "$s" -c "$ROOT" "${cmds[0]}"
		for c in "${cmds[@]:1}"; do
			tmux split-window -t "$s" -c "$ROOT" "$c"
			tmux select-layout -t "$s" tiled
		done
		if [ -n "${TMUX:-}" ]; then tmux switch-client -t "$s"; else tmux attach -t "$s"; fi
	else
		echo "Ni macOS ni tmux : lancez un terminal par commande : $(printf './dev.sh %s  ' "$@")" >&2
		exit 1
	fi
}

case "${1:-}" in
	-1 | --une-fenetre) ONE=1; shift ;;
esac

case "${1:-all}" in
	all) with_extras core front dongle ;;
	sim) with_extras core front simu ;;
	core) run_core ;;
	front | frontend) run_front ;;
	dongle) run_dongle ;;
	simu) run_sim ;;
	tuya) run_tuya ;;
	bbox) run_bbox ;;
	deco) run_deco ;;
	sonos) run_sonos ;;
	firetv) run_firetv ;;
	esphome) run_esphome ;;
	zwavejs) run_zwavejs ;;
	zwave) run_zwave ;;
	meteo) run_meteo ;;
	camera | cameras) run_camera ;;
	agent) run_agent ;;
	wireguard | wg) run_wireguard ;;
	stop)
		for n in $SERVICES; do stop "$n"; done
		close_terminals
		;;
	stop-only) for n in $SERVICES; do stop "$n"; done ;;
	status)
		for n in $SERVICES; do
			if info=$(running "$n"); then echo "$n : lancé (pid ${info%% *})"; else echo "$n : arrêté"; fi
		done
		;;
	-h | --help | help) sed -n '2,43p' "$0" | sed 's/^# \{0,1\}//' ;;
	*) echo "Commande inconnue : $1 (voir ./dev.sh help)" >&2; exit 2 ;;
esac
