# Connecteur Bbox (`ion-bbox`)

Supervise une Bbox de Bouygues Telecom par son API locale (`/api/v1/...`), sans compte ni
cloud : état de la box, lien Internet, débit, et un objet par appareil du réseau local avec son
état de connexion (pour détecter, par exemple, l'arrivée d'un téléphone sur le Wi-Fi). Un processus d'environ 8 Mo, à lancer sur n'importe quelle
machine du réseau de la box.

## Lancer

```sh
make build
./bin/ion-bbox                                         # https://mabbox.bytel.fr, sans mot de passe
BBOX_PASSWORD='…' ./bin/ion-bbox                       # + appareils connectés et redémarrage
./bin/ion-bbox -url https://192.168.10.254 -insecure   # par l'adresse IP de la box
./bin/ion-bbox -dump                                   # affiche les réponses brutes de l'API et quitte
```

`mabbox.bytel.fr` n'est résolu que par le DNS de la box : si la machine utilise un autre DNS
(Pi-hole, AdGuard, DNS public), passez par l'adresse IP de la box avec `-insecure`, car son
certificat ne couvre que le nom.

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `bbox` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-url` | `https://mabbox.bytel.fr` (`$BBOX_URL`) | adresse de l'API de la box |
| `-bbox-password` | `$BBOX_PASSWORD` | mot de passe d'administration de la box (celui de l'interface mabbox) |
| `-insecure` | `false` | ne pas vérifier le certificat TLS (adresse IP) |
| `-track` | `$BBOX_TRACK` | adresses MAC, séparées par des virgules, des seuls appareils à exposer ; vide = tous |
| `-away-delay` | `3m` | temps de déconnexion avant qu'un appareil passe absent |
| `-poll` | `10s` | lecture de l'état de la box, du lien Internet et du débit |
| `-hosts-poll` | `30s` | lecture de la liste des appareils connectés |

Sans mot de passe, seules les données publiques sur le réseau local sont lues (état, lien,
débit). La liste des appareils connectés et le redémarrage demandent le mot de passe ; le
connecteur ouvre alors une session (cookie `BBOX_ID`) et la rouvre quand elle expire.

## Appareils

### La box : `bbox.<numéro de série>`

| Capacité | Attributs | Commandes / signaux |
| --- | --- | --- |
| `x-bbox.device` | `reachable` (la box répond), `model`, `firmware`, `uptime` (s), `boots`, `memory` (% utilisé) | `reboot` (mot de passe requis) |
| `temperature` (catalogue) | `value` (°C), si la box la donne | |
| `x-bbox.wan` | `online`, `ip` (IP publique), `link` (`ftth`, `vdsl`, `adsl`…), `rx` / `tx` (débit instantané, Mbit/s), `rx_max` / `tx_max` (débit maximal de la ligne, Mbit/s) | |
| `x-bbox.lan` | `hosts` (appareils actifs), `wifi`, `ethernet` | signaux `joined` et `left` `{mac, name, ip}` |

### Appareils du réseau : `bbox.<mac sans les deux-points>`

Chaque appareil listé par la box (`/api/v1/hosts`, mot de passe requis) devient un objet, nommé
d'après son nom d'hôte (renommable dans Ion), y compris ceux qu'elle a vus par le passé et
qui sont déconnectés. Avec `-track`, seules les adresses MAC données sont exposées.

| Capacité | Attributs |
| --- | --- |
| `x-bbox.presence` | `home` (présent, avec le délai d'absence), `connected` (connecté au dernier relevé, brut), `wifi`, `link` (`Ethernet`, `Wifi 2.4`, `Wifi 5`…), `ip`, `mac`, `hostname` |

Un téléphone en veille coupe régulièrement son Wi-Fi : `home` ne passe à faux qu'après
`-away-delay` (3 min) sans connexion, alors que `connected` suit la box à chaque relevé
(toutes les 30 s). Pour une automatisation « Frédéric rentre », déclenchez sur le passage de
`x-bbox.presence.home` à vrai sur l'objet du téléphone. Les signaux `x-bbox.lan.joined` et
`left` de la box suivent les mêmes transitions, pour tous les appareils exposés.

Attention, les téléphones récents utilisent par défaut une adresse MAC privée par réseau Wi-Fi :
elle reste stable pour un réseau donné, mais diffère de l'adresse matérielle.

Exemples :

```sh
curl -X POST localhost:8080/api/devices/bbox.AN20xxxxxxxx/actions -d '{"cmd":"x-bbox.device.reboot"}'
```

Dans l'éditeur, le signal `x-bbox.lan.joined` permet par exemple d'être prévenu de l'arrivée
d'un appareil inconnu, et `x-bbox.wan.online` de réagir à une coupure Internet.

## Limites actuelles

- Développé d'après le format de l'API documenté par Bouygues et repris par les clients open
  source (pybbox2, bbox_exporter), et testé contre une box simulée : à valider sur la vraie box
  (`-dump` affiche ce qu'elle répond).
- Lecture par sondage, pas d'abonnement aux notifications de la box.
- Pas encore de Wi-Fi (activer, couper, invité), de téléphonie (appels manqués), ni de
  statistiques de la ligne fibre ou xDSL.
