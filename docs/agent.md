# Agent de supervision : `ion-agent`

`ion-agent` fait d'une machine du homelab un objet Ion : processeur, mémoire, disques,
température, débit réseau et durée d'allumage. On en lance un sur chaque serveur (MXQ Pro,
Raspberry Pi, Mac mini). Comme les autres connecteurs en Go, il ne cherche pas le core : sur une
autre machine que celle du core, il faut lui donner l'adresse du broker avec `-broker`.

La machine est aussi vue par la Bbox et par les Deco. L'agent publie l'adresse MAC de son
interface principale (celle de la route par défaut) : l'espace **Objets** propose alors « Même
appareil ? », et une fois la fusion faite, un seul objet réunit l'agent (CPU, mémoire), la Bbox
(IP, présence) et le Deco (rattachement Wi-Fi). Voir `objets-fusionnes.md`.

## Lancer

```sh
./ion-agent                                   # sur la machine du core : broker tcp://127.0.0.1:1883
./ion-agent -broker tcp://192.168.10.5:1883 -disks "/,/srv/nas=nas" -hot 75
./ion-agent -dump                             # affiche un relevé et s'arrête
```

| Option | Rôle |
| --- | --- |
| `-broker` (`ION_BROKER`) | broker MQTT du core |
| `-node` (`AGENT_NODE`) | identifiant du nœud, `host-<nom de la machine>` par défaut |
| `-name` (`AGENT_NAME`) | nom de l'objet, le nom de la machine par défaut |
| `-poll` | intervalle des relevés, 30 s |
| `-disks` (`AGENT_DISKS`) | points de montage suivis, séparés par des virgules : `chemin` ou `chemin=libellé`. Le premier est `x-host.disk`, les suivants `x-host.disk.<libellé>` |
| `-iface` (`AGENT_IFACE`) | interface dont on publie la MAC et l'IP ; vide = celle de la route par défaut |
| `-hot` | température (°C) au-dessus de laquelle le signal `x-host.alert.hot` part ; 0 = jamais. Il ne repart qu'après une baisse de 3 °C |
| `-password` (`ION_PASSWORD`) | mot de passe du nœud si le core a un fichier d'authentification |

### Rien n'arrive dans Ion ?

1. `./ion-agent -dump` : affiche un relevé local sans rien envoyer. Si les valeurs sont là, la
   collecte marche.
2. Le journal doit montrer `connected to broker` puis `host agent running`. S'il reste sur
   `connecting to the core's broker` (avec un avertissement au bout de 10 s), l'agent ne joint pas
   le broker : vérifier `-broker tcp://<IP de la machine du core>:1883`, que le core écoute bien
   sur le réseau (option `-mqtt`, `:1883` par défaut), et le pare-feu de cette machine (macOS
   demande d'autoriser `ion` la première fois).
3. Si le core a un fichier d'authentification (`-auth`), y ajouter le nœud `host-<nom>` et passer
   `-password`.
4. Une fois connecté, l'objet apparaît dans l'espace **Objets** sous le nom de la machine, et le
   connecteur `host-<nom>` dans la page **Connecteurs**.

Sur la MXQ Pro, l'interface s'appelle souvent `end0` : l'agent la trouve seul par la table de
routage.

### Au démarrage de la machine (Linux, systemd)

```ini
# /etc/systemd/system/ion-agent.service
[Unit]
Description=Ion, agent de supervision
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/ion-agent -broker tcp://192.168.10.5:1883
Restart=always
DynamicUser=yes

[Install]
WantedBy=multi-user.target
```

Puis `sudo systemctl enable --now ion-agent`. L'agent n'a besoin d'aucun droit particulier.

## Données

| Capacité | Données |
| --- | --- |
| `x-host.system` | nom, système, architecture, noyau, interface, IP, nombre de cœurs, durée d'allumage (s) |
| `x-host.cpu` | utilisation (%), charge moyenne sur 1, 5 et 15 min |
| `x-host.memory` | utilisation (%), occupée et totale (Mo), swap (%) |
| `x-host.disk`, `x-host.disk.<libellé>` | utilisation (%), libre et total (Go), point de montage |
| `x-host.network` | débits reçu et envoyé sur l'interface principale (Mbit/s) |
| `temperature` | température du processeur ou du SoC (Linux seulement) |
| `x-host.alert` | signal `hot` quand la température dépasse `-hot` |

L'état « en ligne » est celui du nœud : si la machine s'éteint ou perd le réseau, le core le voit
par la Last Will MQTT, et une automatisation peut réagir (« NAS hors ligne depuis 5 min »).

## Systèmes

- **Linux** (arm64, armv7, armv6, amd64) : `/proc` et `/sys`. Température : la zone thermique
  marquée CPU ou SoC, sinon la plus chaude.
- **macOS** : `sysctl`, `vm_stat`, `ps`, `netstat` et `route`. Pas de température (elle demande
  des API privées). L'utilisation du processeur est la somme des processus (`ps`), donc un peu
  moins précise que sous Linux.
