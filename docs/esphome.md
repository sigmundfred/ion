# Connecteur ESPHome (`ion-esphome`)

Rend visibles dans Ion les appareils [ESPHome](https://esphome.io) du réseau local, comme
l'intégration ESPHome de Home Assistant, sans Home Assistant. Il parle l'**API native** des
appareils (TCP 6053, protobuf), chiffrée **Noise** (`Noise_NNpsk0_25519_ChaChaPoly_SHA256`) ou
en clair, et les trouve tout seul par **mDNS** (`_esphomelib._tcp`). Un seul processus gère tous
les appareils ; il peut tourner sur la machine du core ou sur une autre du même réseau.

- **États** : poussés par les appareils en temps réel (pas de sondage).
- **Commandes** : envoyées dès réception, l'appareil renvoie son nouvel état.
- **Reconnexion** : immédiate quand l'appareil se réannonce en mDNS (redémarrage, OTA), sinon
  toutes les 1 s à 1 min. Un appareil muet est déclaré hors ligne après 90 s.

## Côté ESPHome

Il suffit du composant `api:` dans le YAML de l'appareil, avec de préférence une clé :

```yaml
api:
  encryption:
    key: "px7tsbK3C7bpXHr2OevEV2ZMg/FXNYHQs5Mr5pmZJlU="   # 32 octets en base64
```

Une clé se génère avec `openssl rand -base64 32` (ou sur esphome.io, page du composant API).
Les anciens appareils avec `api: password:` sont acceptés (`-api-password`). Le composant
`mdns:` est actif par défaut ; sans lui, donner l'adresse avec `-hosts`.

## Lancer

```sh
make build
./bin/ion-esphome -list 10s                         # cherche 10 s, affiche ce qui serait créé, sans core
./bin/ion-esphome -broker tcp://192.168.1.10:1883   # connecteur normal
```

Avec `./dev.sh`, le connecteur est lancé par défaut (`ESPHOME=off` dans `dev.env` pour s'en
passer) et lit ses réglages dans `dev.env` :

```sh
ESPHOME_KEY=px7tsbK3C7bpXHr2OevEV2ZMg/FXNYHQs5Mr5pmZJlU=        # clé commune
ESPHOME_KEYS=garage=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=  # clé propre à un appareil (nom=clé)
ESPHOME_HOSTS=192.168.20.15,cave.local=AAEC…=                     # appareils hors de portée du mDNS
```

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `esphome` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-key` | `$ESPHOME_KEY` | clé de chiffrement commune, pour les appareils qui annoncent le chiffrement |
| `-keys` | `$ESPHOME_KEYS` | clés par appareil : `nom=clé,nom2=clé2` (nom ESPHome, `esphome: name:`) |
| `-hosts` | `$ESPHOME_HOSTS` | appareils donnés à la main : `hôte[:port][=clé]`, séparés par des virgules |
| `-api-password` | `$ESPHOME_PASSWORD` | ancien mot de passe d'API (`api: password:`) |
| `-ignore` | `$ESPHOME_IGNORE` | noms d'appareils à laisser de côté |
| `-no-discovery` | `false` | pas de mDNS (`-hosts` seulement) |
| `-discover-every` | `1m` | intervalle des requêtes mDNS (les annonces sont entendues tout de suite) |
| `-include-disabled` | `false` | expose aussi les entités « désactivées par défaut » |
| `-device-logs` | vide | relaie les journaux des appareils : `error`, `warn`, `info` ou `debug` |
| `-timezone` | fuseau local | fuseau POSIX donné aux appareils qui demandent l'heure |
| `-list` | `0` | cherche pendant la durée donnée, affiche les objets et leurs valeurs, puis s'arrête |

La clé commune n'est utilisée que pour un appareil qui annonce le chiffrement (TXT
`api_encryption`) ou donné par `-hosts` ; s'il répond en clair, le connecteur se reconnecte sans
clé. Une clé propre à un appareil (`-keys`, ou `=clé` dans `-hosts`) n'a pas ce repli : un
appareil censé être chiffré qui répond en clair est refusé. Une clé fausse est signalée
(`invalid encryption key`), comme un appareil chiffré sans clé connue.

## Objets créés

Les identifiants sont tirés de l'adresse MAC, stable même si l'appareil est renommé :

- **l'appareil** : `esphome.<mac>`, nommé d'après `friendly_name`, rangé dans sa pièce
  (`area:` du YAML) ; il porte les capteurs et le reste des entités ;
- **chaque sous-appareil** (`devices:` d'ESPHome 2025.7+) : `esphome.<mac>-d<id>`, avec son nom
  et sa pièce, comme dans Home Assistant ;
- **plusieurs actionneurs du même genre** (carte à 4 relais, relais + lumière…) : chaque
  actionneur devient son propre objet `esphome.<mac>-<entité>`, comme les voies d'une multiprise
  Tuya, pour pouvoir les ranger et les piloter séparément. Un appareil avec un seul actionneur
  (prise, ampoule) reste un seul objet.

Le core propose de **fusionner** l'objet avec ce que voient la Bbox et les Deco (même adresse MAC,
voir `docs/objets-fusionnes.md`).

Chaque entité est exposée sous une capacité `x-esphome.<entité>` (nom de l'entité en minuscules,
sans accents : « Relais 2 » donne `x-esphome.relais_2`) avec tout ce qu'ESPHome sait d'elle. Les
entités qui correspondent au catalogue Ion alimentent aussi la capacité du catalogue (tuiles,
historique, automatisations génériques), la première entité de chaque genre l'emportant :

| Entité ESPHome | Capacité `x-esphome.<entité>` : attributs / commandes | Catalogue Ion |
| --- | --- | --- |
| `sensor` | `value` (unité de l'entité, arrondie à `accuracy_decimals`) | `temperature` (°C, °F et K convertis), `humidity`, `illuminance`, `power.watts` (W, kW), `power.energy` (kWh, Wh), `battery.level`, `link.rssi` (signal Wi-Fi) selon `device_class` |
| `binary_sensor` | `on` | `motion` (motion, occupancy, presence), `contact` (door, window, opening, garage_door), `battery.low` |
| `text_sensor` | `value` | |
| `switch` | `on` / `on`, `off`, `toggle` | `onoff` |
| `light` | `on`, `brightness`, `color`, `ct` (mireds), `effect` / `on`, `off`, `toggle`, `set {brightness, color, ct, effect, transition, flash}` | `onoff`, `level`, `color` |
| `fan` | `on`, `speed`, `oscillating`, `direction`, `preset` / `on`, `off`, `toggle`, `set {…}` | `onoff` |
| `cover` | `position`, `tilt`, `moving` / `open`, `close`, `stop`, `set {position, tilt}` | `cover` |
| `valve` | `position`, `moving` / `open`, `close`, `stop`, `set {position}` | |
| `lock` | `state`, `locked`, signal `jammed` / `lock`, `unlock`, `open` (`code` si demandé) | `lock` |
| `climate` | `mode`, `action`, `current`, `target`, `target_low`, `target_high`, `humidity`, `target_humidity`, `fan_mode`, `swing_mode`, `preset` / `set {…}` | `thermostat` (plage de l'appareil ; `eco` = préréglage Eco), `temperature` |
| `number` | `value` (min, max, pas) / `set {value}` | |
| `select` | `value` (options) / `set {value}` | |
| `text` | `value` (jamais pour un mot de passe) / `set {value}` | |
| `button` | `press` | |
| `siren` | `on` / `on {tone, duration, volume}`, `off`, `toggle` | `onoff` |
| `media_player` | `state`, `volume`, `muted` / `play`, `pause`, `toggle`, `stop`, `mute`, `unmute`, `set_volume`, `play_media {url, announce}`, `turn_on`, `turn_off` | `media` (sans `next` ni `previous`), `volume` |
| `alarm_control_panel` | `state` / `disarm`, `arm_home`, `arm_away`, `arm_night`, `arm_vacation`, `arm_custom_bypass`, `trigger` (selon l'appareil, `code`) | |
| `date`, `time`, `datetime` | `value` (`2026-12-31`, `07:30:00`, `2026-12-31T07:30:00+01:00`) / `set {value}` | |
| `event` | signal `fired {type}` | `button.press` (device_class button ou doorbell ; `double`/`long` déduits du type) |
| `update` | `installed`, `latest`, `title`, `in_progress`, `progress` / `install`, `check` | |

Les entités de configuration et de diagnostic (catégorie `config` ou `diagnostic`) restent sous
`x-esphome.*` sans prendre une capacité d'actionneur du catalogue (un bouton « Redémarrer »
n'est pas une prise) ; le signal Wi-Fi et la batterie alimentent quand même `link` et `battery`.

Chaque objet a aussi `x-esphome.node` : `online` (connexion à l'appareil), `version` (ESPHome)
et `ip`.

### Actions de l'appareil (`api: actions:`)

Les actions déclarées dans le YAML deviennent des commandes de `x-esphome.action`, avec leurs
arguments typés (booléen, entier, nombre, texte ; les listes s'écrivent `"1,2,3"`) :

```sh
curl -X POST localhost:8080/api/devices/esphome.aabbccddeeff/actions \
  -d '{"cmd":"x-esphome.action.notifier","args":{"message":"Bonjour","n":3}}'
```

### Ce que l'appareil demande à « Home Assistant »

- `homeassistant.action` et `homeassistant.event` deviennent les signaux
  `x-esphome.ha.action {service, data}` et `x-esphome.ha.event {event, data}` (data en JSON) sur
  l'objet principal : une automatisation Ion peut y réagir. Les modèles (`data_template`) sont
  transmis tels quels, non évalués.
- La plateforme `time: - platform: homeassistant` reçoit l'heure et le fuseau du connecteur.
- Les capteurs `platform: homeassistant` (états importés de HA) ne reçoivent rien : le connecteur
  journalise une fois chaque entité demandée.

Exemples :

```sh
curl -X POST localhost:8080/api/devices/esphome.aabbccddeeff-relais_2/actions -d '{"cmd":"onoff.toggle"}'
curl -X POST localhost:8080/api/devices/esphome.aabbccddeeff-ruban/actions -d '{"cmd":"color.set","args":{"value":{"h":30,"s":80}}}'
curl -X POST localhost:8080/api/devices/esphome.aabbccddeeff/actions -d '{"cmd":"x-esphome.mode.set","args":{"value":"Manuel"}}'
```

## Par rapport à l'intégration de Home Assistant

Couvert : découverte mDNS et reconnexion à l'annonce, chiffrement Noise et ancien mot de passe,
toutes les plateformes d'entités sauf la caméra, sous-appareils et pièces, actions de
l'appareil, actions et events HA envoyés par l'appareil, heure, journaux de l'appareil,
entités désactivées par défaut masquées, appareils en sommeil profond (les valeurs restent, l'objet
passe hors ligne).

Pas encore : caméra (`esp32_camera`), proxy Bluetooth, assistant vocal, proxy Z-Wave/série,
import d'états HA vers l'appareil, pose d'une clé sur un appareil non chiffré, mises à jour OTA
depuis le tableau de bord ESPHome (la commande `install` d'une entité `update` fonctionne).

## Limites actuelles

- Testé contre un appareil ESPHome simulé (API en clair et chiffrée, échange Noise vérifié aussi
  avec la bibliothèque Python qu'utilise Home Assistant) ; à valider sur de vrais appareils.
- La découverte mDNS demande que le multicast passe (même réseau, Docker en `--network host`).
  Sinon, `-hosts`.
