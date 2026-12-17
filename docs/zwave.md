# Connecteur Z-Wave (`ion-zwave`)

Rend visibles dans Ion les appareils Z-Wave (prises, relais, variateurs, volets, serrures,
thermostats, détecteurs, télécommandes) d'une clé USB Z-Wave (Aeotec Z-Stick 7, Zooz ZST39,
Home Assistant Connect ZWA-2, Nortek HUSBZB-1…). La clé est pilotée par
[Z-Wave JS](https://zwave-js.github.io/node-zwave-js/) au travers de **Z-Wave JS Server**,
et `ion-zwave` suit ce serveur par son API websocket (port 3000).

```
clé USB ── Z-Wave JS Server (Node.js) ──websocket── ion-zwave ──MQTT── core Ion
```

Les deux processus peuvent tourner sur des machines différentes : la clé sur un vieux Raspberry Pi
au centre de la maison, le core ailleurs.

## Pourquoi passer par Z-Wave JS

Ion vise du matériel contraint (MXQ Pro, vieux RPi). Le choix le plus léger *et réaliste* :

- **Un pilote Z-Wave natif en Go** serait le plus sobre en mémoire, mais il faudrait réécrire
  ce que zwave-js fait depuis des années : l'API série des clés 500/700/800, l'interview des
  nœuds, une cinquantaine de classes de commandes, la sécurité **S0 et S2** (échange de clés
  ECDH, CTR_DRBG, CCM, PIN/DSK), SmartStart, Long Range, la mise à jour des clés, et surtout
  la **base de configuration de ~2 000 appareils** (paramètres, corrections de bugs par modèle).
  Des mois de travail, et des appareils qui se comporteraient mal faute de ces corrections.
- **Z-Wave JS UI** (ex-zwavejs2mqtt) ajoute une interface web et un pont MQTT : inutile ici, plus
  lourd, et son format MQTT n'est pas celui d'Ion.
- **Z-Wave JS Server** seul est le cœur dont se sert Home Assistant : zwave-js + un websocket,
  sans interface. Mesuré à **~130 Mo de RAM** (Node.js 22, zwave-js 15.34, quelques nœuds) ;
  `ion-zwave` lui-même tient en **~10 Mo**. Ça passe sur un MXQ Pro (1 à 2 Go) ou un RPi 3.
  Un RPi 1 / Zero (512 Mo, ARMv6) est trop juste : Node.js n'y est plus distribué.

C'est donc Z-Wave JS Server, que le connecteur suit comme le fait Home Assistant.

## Installer Z-Wave JS Server

Il faut Node.js 20 ou plus.

```sh
npm install -g @zwave-js/server@3          # ou npx @zwave-js/server@3 sans installer
zwave-server /dev/ttyACM0 --config examples/zwave-js/config.cjs
```

- Port série : `/dev/ttyACM0` ou mieux `/dev/serial/by-id/usb-…` sous Linux, `/dev/cu.usbmodem…`
  sur Mac (`ls /dev/cu.*`). Sur un RPi, ajouter l'utilisateur au groupe `dialout`.
- `examples/zwave-js/config.cjs` crée au premier lancement les **clés réseau** (S0, S2,
  Long Range) dans `zwave-js/keys.json` (dossier `$ZWAVE_JS_DIR`, par défaut `zwave-js/` à la
  racine d'Ion, non versionné) et y range le cache de zwave-js. **Sauvegarder `keys.json`** :
  sans lui, tous les appareils inclus en mode sécurisé sont à exclure et à réinclure.
  Pour reprendre une clé déjà utilisée avec Home Assistant ou Z-Wave JS UI, recopier ses clés
  dans `keys.json` (mêmes noms : `S0_Legacy`, `S2_Unauthenticated`, `S2_Authenticated`,
  `S2_AccessControl`, en hexadécimal) et son dossier de cache.
- Option `--port 3000` (défaut), `--host 127.0.0.1` pour n'écouter qu'en local.
- Avec Docker : image `zwavejs/zwave-js-ui` (plus lourde, mais avec son interface) ; activer
  « WS Server » dans ses réglages, `ion-zwave` s'y branche pareil.

Exemple de service systemd sur le RPi :

```ini
[Unit]
Description=Z-Wave JS Server
After=network.target

[Service]
User=pi
Environment=ZWAVE_JS_DIR=/var/lib/zwave-js
ExecStart=/usr/bin/zwave-server /dev/serial/by-id/usb-XXXX --config /opt/ion/examples/zwave-js/config.cjs --host 0.0.0.0
Restart=always

[Install]
WantedBy=multi-user.target
```

## Lancer le connecteur

```sh
make build
./bin/ion-zwave -url ws://127.0.0.1:3000 -dump                       # état brut de zwave-js, sans core
./bin/ion-zwave -broker tcp://192.168.1.10:1883 -url ws://rpi-zwave:3000
```

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `zwave` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-url` | `ws://127.0.0.1:3000` (`$ZWAVE_URL`) | adresse websocket de Z-Wave JS Server |
| `-dump` | | affiche l'état envoyé par le serveur (nœuds, valeurs) et s'arrête |
| `-debug` | | journaux détaillés |

Si le serveur est absent ou redémarre, le connecteur réessaie (2 s à 30 s) et republie tout à la
reconnexion ; les nœuds exclus entre-temps disparaissent d'Ion.

Avec `./dev.sh` (voir `dev.env.example`) :

- `ZWAVE_DEVICE=/dev/cu.usbmodem…` : `./dev.sh` ouvre un terminal **zwavejs** qui lance
  Z-Wave JS Server (`npx @zwave-js/server@3`, données dans `zwave-js/`) et un terminal **zwave**
  pour le connecteur ;
- `ZWAVE_URL=ws://rpi:3000` seul : serveur déjà lancé ailleurs, seul le connecteur est ouvert ;
- `./dev.sh zwavejs` et `./dev.sh zwave` les lancent à la main.

## Objets créés

Un objet par nœud, `zwave.n<numéro>` (le numéro de nœud Z-Wave). Quand un appareil a plusieurs
voies qui commandent chacune quelque chose (double relais, multiprise), chaque voie devient un
objet `zwave.n<numéro>-e<voie>`, avec ses propres mesures (compteur de la voie) ; le reste
(batterie, état du nœud) reste sur `zwave.n<numéro>`. Le nom par défaut vient de la base zwave-js
(« Double Switch 2 »…), à renommer dans Ion.

| Z-Wave (classe de commandes) | Ion |
| --- | --- |
| Binary Switch | `onoff` |
| Multilevel Switch (variateur) | `level` + `onoff` (0–99 ↔ 0–100 %, « on » = dernier niveau) |
| Multilevel Switch d'un volet (Open/Close, classe « Window Covering », « Motor ») | `cover` (open/close/stop/set) |
| Color Switch | `color` (teinte/saturation) |
| Door Lock | `lock` |
| Thermostat Mode + Setpoint | `thermostat` (off/heat/cool/auto/eco, consigne en °C, °F converti) |
| Multilevel Sensor : température, humidité, luminosité (lux), puissance | `temperature`, `humidity`, `illuminance`, `power.watts` |
| Meter (kWh, W) | `power.energy`, `power.watts` |
| Binary Sensor « Motion », « Door/Window » | `motion`, `contact` |
| Notification « Motion sensor status », « Door state » | `motion`, `contact` |
| Battery | `battery` (niveau, faible) |
| Central Scene | signal `button.press` (`single`, `double`, `long`) |

Chaque nœud a aussi `x-zwave.node` : `status` (`alive`, `awake`, `asleep`, `dead`), `ready`
(interview finie), `security`, `firmware`, `node_id`, et les commandes `ping`, `refresh` (relit
les valeurs) et `set_value` pour tout le reste (paramètres de configuration…) :

```json
{"cmd": "x-zwave.node.set_value", "args": {"cc": 112, "property": "3", "value": "10"}}
```

`cc` = numéro de la classe (112 = Configuration), `property` et `key` comme dans `-dump`,
`value` en JSON (`true`, `42`, `"texte"`), `endpoint` facultatif.

Une commande vers un appareil **endormi** (sur pile) est acceptée tout de suite : zwave-js la garde
et l'envoie au prochain réveil de l'appareil.

### Le contrôleur

L'objet `zwave.controller` représente la clé : `x-zwave.controller` avec `connected` (serveur
joint), `home_id`, `state` (`idle`, `including`, `excluding`), `dsk` (appareil S2 qui attend son
code PIN), `last` (dernière inclusion/exclusion), `nodes`, `driver`. Commandes : `include` et
`exclude` (`seconds`, 60 par défaut), `stop`, `pin`, `provision` (SmartStart), `rebuild_routes`.

## Inclure, exclure

Tout se fait depuis la page **Connecteurs** de l'interface, carte « Z-Wave » :

1. **Inclure** (1, 2 ou 4 min) : la clé passe en inclusion, puis appuyer sur le bouton
   d'inclusion de l'appareil (souvent 3 appuis rapides, voir sa notice). Il apparaît dans la liste
   de la carte ; l'inclusion repart d'elle-même tant que la durée n'est pas écoulée, pour en
   inclure plusieurs à la suite. Le nom et les mesures arrivent à la fin de l'interview (quelques
   secondes, plus pour un appareil sur pile qu'il faut parfois réveiller).
2. **Sécurité S2** : les niveaux demandés par l'appareil sont accordés. Pour une serrure ou un
   appareil « S2 Authenticated », la carte demande le **code PIN** : les 5 premiers chiffres de
   la clé DSK imprimée sur l'appareil ou sa boîte (la carte affiche la fin de la DSK pour vérifier).
3. **Exclure un objet** : la clé passe en exclusion, appuyer sur le bouton de l'appareil à
   retirer. À faire aussi avant de réinclure un appareil qui a appartenu à un autre réseau.

**SmartStart** : envoyer le texte du QR code de l'appareil (commence par `90`) avec
`x-zwave.controller.provision` ; l'appareil s'inclut seul à sa mise sous tension.

**Supprimer** un objet Z-Wave dans Ion ne l'exclut pas : si le nœud est mort (ne répond plus),
il est retiré de la clé (`remove_failed_node`) ; s'il répond encore, il reviendra au prochain
démarrage : utiliser **Exclure**.

## Pas fait

Configuration des paramètres par formulaire (passer par `set_value`), associations, mise à jour
des firmwares, sauvegarde NVM de la clé, Window Covering CC (volets récents, classe 106 : utiliser
`set_value`), sirènes, codes utilisateurs des serrures, capteurs autres que ceux du tableau. Essayé
contre zwave-js 15.34 / Z-Wave JS Server 3.13 avec des nœuds simulés (`mock-server` de zwave-js),
pas encore avec une vraie clé.
