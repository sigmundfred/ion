# Connecteur TP-Link Deco (`ion-deco`)

Supervise un réseau mesh TP-Link Deco par l'API locale du Deco principal (celle de sa page web),
sans le cloud TP-Link : état de chaque Deco, lien Internet, et un objet par appareil du réseau
avec sa présence, pour détecter par exemple l'arrivée d'un téléphone.

## Lancer

```sh
make build
./bin/ion-deco -probe                     # vérifie que l'adresse est un Deco compatible, sans se connecter
DECO_PASSWORD='…' ./bin/ion-deco -dump    # affiche les réponses du Deco et quitte
DECO_PASSWORD='…' ./bin/ion-deco          # lance le connecteur
```

Avec `./dev.sh`, il suffit de renseigner `DECO_PASSWORD` dans `dev.env`.

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `deco` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-url` | `http://192.168.68.1` (`$DECO_URL`) | adresse du Deco principal |
| `-deco-password` | `$DECO_PASSWORD` | mot de passe du compte propriétaire |
| `-insecure` | `false` | accepter le certificat auto-signé (adresse en `https`) |
| `-track` | `$DECO_TRACK` | adresses MAC, séparées par des virgules, des seuls appareils à exposer ; vide = tous |
| `-away-delay` | `3m` | temps de déconnexion avant qu'un appareil passe absent |
| `-poll` | `30s` | intervalle de lecture |
| `-yield` | `1m` | pause quand l'application Deco a pris la session |

## Mot de passe et application Deco

Le Deco veut le mot de passe du compte **propriétaire** (celui de l'application Deco) ; un compte
gestionnaire est refusé. Après un refus, le connecteur n'essaie plus jusqu'à son redémarrage, car
le Deco bloque les connexions après plusieurs échecs.

Le Deco ne garde qu'une session propriétaire : le connecteur peut déconnecter l'application du
téléphone, et inversement. Dans ce second cas il attend `-yield` avant de se reconnecter, et les
présences restent telles quelles. Pour ne plus être gêné, invitez un second compte TP-Link comme
gestionnaire (« Managers » dans l'application) et utilisez ce compte sur le téléphone.

## Appareils

### Les Deco : `deco.<mac sans séparateurs>`

| Capacité | Attributs | Commandes / signaux |
| --- | --- | --- |
| `x-deco.device` | `online`, `model`, `firmware`, `hardware`, `role` (`master`, `slave`), `ip`, `mac`, `clients` (appareils reliés à ce Deco) ; Deco principal : `cpu`, `memory` (%) ; autres : `signal_2g`, `signal_5g` (niveau de la liaison mesh) | `reboot` (ce Deco seulement) |
| `x-deco.wan` (principal) | `online`, `ip` (adresse côté box, donc privée si le Deco est derrière elle), `link`, `rx` / `tx` (somme des débits des appareils, Mbit/s) | |
| `x-deco.lan` (principal) | `hosts`, `wifi`, `ethernet`, `guest` | signaux `joined` et `left` `{mac, name, ip, deco}` |

### Appareils du réseau : `deco.<mac sans séparateurs>`

| Capacité | Attributs |
| --- | --- |
| `x-deco.presence` | `home` (présent, avec le délai d'absence), `connected` (brut), `wifi`, `guest`, `link` (`Ethernet`, `Wifi 2.4`, `Wifi 5`, `Wifi 6` : la bande en GHz), `deco` (Deco de rattachement), `ip`, `mac`, `hostname`, `rx` / `tx` (Mbit/s) |

Pour une automatisation « Frédéric rentre », déclenchez sur le passage de `x-deco.presence.home`
à vrai sur l'objet du téléphone. Les signaux `x-deco.lan.joined` et `left` du Deco principal
suivent les mêmes transitions pour tous les appareils exposés.

Si un Deco ne répond pas, ses appareils gardent leur dernier état au lieu de passer absents. Le
Deco ne liste que les appareils connectés : un appareil apparaît dans Ion à sa première connexion
(ou tout de suite avec `-track`). Les téléphones utilisent souvent une adresse MAC privée, stable
pour un réseau Wi-Fi donné.

```sh
curl -X POST localhost:8080/api/devices/deco.788cb5xxxxxx/actions -d '{"cmd":"x-deco.device.reboot"}'
```

## Limites actuelles

- Protocole repris des clients open source ha-tplink-deco et tplinkrouterc6u, testé contre un
  Deco simulé et essayé sur de vrais Deco M4R (firmware 1.6.2) : états, appareils et débits lus.
  Le redémarrage n'a pas encore été essayé en vrai.
- Si la machine quitte le réseau des Deco (portable emporté), le Deco principal passe hors ligne
  et les présences restent figées à leur dernière valeur.
- Les débits sont supposés en kbit/s dans l'API, à confirmer avec un test de débit.
- L'état du Deco principal ne passe hors ligne qu'après deux lectures sans réponse.
- Le firmware des Deco S7 à session « outer » n'est pas pris en charge.
- Pas encore de réglage du Wi-Fi (activer, couper, invité).
