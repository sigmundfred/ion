# Connecteur Tuya (Smart Life)

`ion-tuya` rend visibles dans Ion les objets d'un compte **Smart Life** ou **Tuya Smart**
(prises, ampoules, interrupteurs, capteurs, volets, thermostats…). Il passe par le cloud Tuya :
un « projet cloud » de la Tuya Developer Platform, lié au compte Smart Life, donne un identifiant
et un secret d'API. Aucune clé locale ni modification des objets n'est nécessaire.

- **Commandes** : API OpenAPI de Tuya (une requête par commande, réponse en moins d'une seconde
  en général).
- **États** : en temps réel par le service de messages de Tuya (Pulsar sur websocket), plus une
  relecture complète lente (toutes les 30 minutes par défaut) qui sert de filet de sécurité.
  Sans le service de messages, la relecture passe à 5 minutes.

## 1. Créer le projet cloud (une seule fois)

1. Créer un compte sur [platform.tuya.com](https://platform.tuya.com) (gratuit).
2. **Cloud > Development > Create Cloud Project** :
   - *Industry* : Smart Home ; *Development Method* : Smart Home ;
   - *Data Center* : celui du compte Smart Life. Pour un compte ouvert en France, c'est
     **Central Europe Data Center** (région `eu` du connecteur). Si les objets n'apparaissent pas,
     essayer **Western Europe** (`eu-west`).
   - À l'étape des services, garder **IoT Core** et **Authorization Token Management**, et ajouter
     **Message Service** pour le temps réel.
3. Dans le projet, onglet **Devices > Link App Account > Add App Account** : un QR code s'affiche.
   Dans l'application Smart Life : onglet **Moi**, icône de scan en haut à droite, scanner le code
   et confirmer. Les objets du compte apparaissent dans l'onglet Devices.
4. Onglet **Overview** : noter l'**Access ID/Client ID** et l'**Access Secret/Client Secret**.
5. Pour le temps réel : **Message Service** dans le menu du projet, l'activer (environnement
   *Production*, sinon lancer le connecteur avec `-mq-env event-test`).

Le service IoT Core est offert pour un mois d'essai, prolongeable gratuitement depuis la page du
service (*Extend Trial Period*) pour un usage personnel. À l'expiration, le connecteur journalise
des appels refusés : il faut alors demander la prolongation.

## 2. Vérifier la liste des objets

Sans lancer le core, `-list` affiche les objets trouvés, les capacités Ion choisies et les
valeurs actuelles :

```sh
export TUYA_ACCESS_ID=xxxxxxxxxxxxxxxxxxxx
export TUYA_ACCESS_SECRET=xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
./bin/ion-tuya -list
```

## 3. Lancer le connecteur

```sh
./bin/ion-tuya -broker tcp://192.168.1.10:1883      # adresse du core
```

Les objets apparaissent sous le nœud `tuya` : `tuya.<id Tuya>`, et `tuya.<id>-<n>` pour chaque
voie d'un interrupteur ou d'une multiprise à plusieurs voies.

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `$ION_BROKER` ou `tcp://127.0.0.1:1883` | broker MQTT du core |
| `-node` | `tuya` | identifiant du nœud |
| `-password` | `$ION_NODE_PASSWORD` | mot de passe du nœud si le core utilise `-auth` |
| `-access-id`, `-access-secret` | `$TUYA_ACCESS_ID`, `$TUYA_ACCESS_SECRET` | identifiants du projet cloud |
| `-region` | `$TUYA_REGION` ou `eu` | `eu`, `eu-west`, `us`, `us-east`, `cn`, `in` |
| `-realtime` | `true` | service de messages (temps réel) |
| `-mq-env` | `event` | `event` (production) ou `event-test` |
| `-poll` | `30m` avec temps réel, `5m` sinon | relecture complète |
| `-state` | `tuya-state.json` | noms donnés dans Ion, objets retirés, cache des spécifications |
| `-restore` | | fait réapparaître les objets retirés d'Ion |
| `-list` | | liste les objets et quitte |
| `-endpoint`, `-mq` | | adresses explicites de l'API et du service de messages |

## Quota d'appels

L'offre d'essai d'IoT Core autorise environ **26 000 appels d'API par mois** et 68 000 messages
temps réel. Le connecteur les économise :

- une relecture complète = 1 appel par tranche de 100 objets (plus le renouvellement du jeton,
  environ toutes les 2 heures) ;
- les spécifications des objets sont gardées dans le fichier d'état : un redémarrage ne coûte
  que 2 appels ;
- chaque commande = 1 appel ; l'état est mis à jour tout de suite, puis confirmé par le temps réel.

Avec le temps réel et la relecture par défaut (30 min), on reste autour de 2 000 appels par mois
plus les commandes. Sans temps réel, la relecture toutes les 5 minutes consomme environ 9 000
appels par mois ; ne pas descendre sous 2 minutes.

## Correspondance des données Tuya

| Codes Tuya | Capacité Ion |
| --- | --- |
| `switch_led`, `switch`, `switch_1` | `onoff` |
| `switch_1` … `switch_n` (plusieurs voies) | un objet `onoff` par voie |
| `bright_value_v2`, `bright_value` | `level` (0-100 %) |
| `colour_data_v2`, `colour_data`, `temp_value_v2`, `temp_value`, `work_mode` | `color` (`{h,s}` ou `{ct}` en mireds, 153 = 6500 K, 370 = 2700 K) ; en mode couleur, `level` suit la luminosité de la couleur |
| `cur_power`, `add_ele` | `power.watts`, `power.energy` |
| `va_temperature`, `temp_current` | `temperature` |
| `va_humidity`, `humidity_value` | `humidity` |
| `bright_value` en lecture seule, `illuminance_value` | `illuminance` |
| `pir`, `presence_state` | `motion` |
| `doorcontact_state` | `contact` |
| `battery_percentage`, `va_battery`, `battery_state` | `battery` |
| `control`/`mach_operate`, `percent_control`, `percent_state`, `work_state` | `cover` |
| `temp_set` | `thermostat.target` |
| `switch1_value` … (interrupteurs de scène sans fil) | signal `button.press` (temps réel uniquement) |
| tout le reste | `x-tuya.dp.<code>` : attribut pour chaque donnée lue, commande pour chaque donnée modifiable (argument `value`) |
| connexion de l'objet au cloud | `x-tuya.cloud.online` |

Exemples :

```sh
curl -X POST localhost:8080/api/devices/tuya.bf1234/actions -d '{"cmd":"color.set","args":{"value":{"h":30,"s":80}}}'
curl -X POST localhost:8080/api/devices/tuya.bf1234/actions -d '{"cmd":"x-tuya.dp.countdown_1","args":{"value":600}}'
```

Une commande vers un objet hors ligne répond `unreachable`.

## Limites connues

- Le connecteur ne connaît pas les pièces de l'application Smart Life : elles se rangent dans
  Ion (le core garde la pièce de chaque objet).
- Renommer un objet dans Ion ne le renomme pas dans Smart Life ; le nom choisi dans Ion est
  gardé dans le fichier d'état et l'emporte sur celui du cloud.
- Retirer un objet dans Ion le masque seulement (il reste dans le compte Smart Life) ;
  `-restore` le fait réapparaître.
- Les modes des thermostats Tuya varient d'un fabricant à l'autre : seule la consigne est
  traduite, le mode reste accessible par `x-tuya.dp.mode`.
- Certains volets ont un sens de pourcentage inversé ; il n'y a pas encore d'option pour le
  corriger.
- Le chiffrement du service de messages (AES-ECB ou AES-GCM) est détecté automatiquement ; il n'a
  été testé que sur des messages construits d'après les SDK officiels de Tuya, pas encore sur un
  vrai compte.
