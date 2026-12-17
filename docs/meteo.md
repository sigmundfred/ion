# Connecteur météo (`ion-meteo`)

Chaque lieu configuré devient un objet Ion avec la météo actuelle, la pluie dans l'heure, les
prévisions du jour et du lendemain, et le lever et le coucher du soleil. Ces objets servent dans
le tableau de bord, l'historique et les automatisations comme n'importe quel capteur.

Les données viennent d'[Open-Meteo](https://open-meteo.com) : **aucun compte ni clé**. Open-Meteo
agrège les modèles des services météo nationaux (pour la France, AROME et ARPEGE de Météo-France).
L'API gratuite est réservée à un usage non commercial (10 000 appels par jour) ; le connecteur
fait un appel par lieu toutes les 10 minutes, soit 144 par jour et par lieu.

## Lancer

```sh
make build
./bin/ion-meteo -dump Lyon                       # vérifie l'accès à Open-Meteo et affiche la réponse brute
./bin/ion-meteo -places 'Maison=48.8566,2.3522'  # lance le connecteur avec un lieu
./bin/ion-meteo                                  # sans lieu : on les ajoute depuis l'interface
```

Avec `./dev.sh`, il est lancé par défaut (`METEO=off` dans `dev.env` pour s'en passer).

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `meteo` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-places` | `$METEO_PLACES` | lieux fixes, séparés par `;` (voir plus bas) |
| `-store` | `meteo-places.json` (`$METEO_STORE`) | fichier des lieux ajoutés depuis Ion ; vide = non gardés |
| `-poll` | `10m` | intervalle de mise à jour (Open-Meteo recalcule toutes les 15 minutes) |
| `-model` | `$METEO_MODEL` | modèle imposé, par exemple `meteofrance_seamless` ; vide = le meilleur pour chaque lieu |
| `-forecast-url`, `-geocode-url` | API publiques | pour une instance Open-Meteo hébergée chez soi |
| `-dump` | | affiche la réponse brute pour un lieu (`Lyon` ou `45.75,4.85`) et quitte |

## Ajouter un lieu

**Depuis l'interface** : page *Connecteurs*, carte *meteo*, champs *Nom* et *Commune ou
« lat, lon »*, bouton *Ajouter un lieu*. Sans commune, le nom est cherché comme commune (« Lyon »
suffit). L'objet apparaît aussitôt ; le lieu est gardé dans `meteo-places.json`. Supprimer l'objet
dans Ion oublie le lieu.

**Depuis une automatisation ou l'API** : commande `x-meteo.places.add` de l'objet `meteo.lieux`,
arguments `name`, puis au choix `where` (commune ou `"lat,lon"`) ou `lat` et `lon`.
`x-meteo.places.remove` (`name`) retire un lieu.

```sh
curl -X POST localhost:8080/api/devices/meteo.lieux/actions \
  -d '{"cmd":"x-meteo.places.add","args":{"name":"Chalet","where":"Chamonix"}}'
```

**Au lancement** : `-places` ou `METEO_PLACES`, par exemple
`Maison=48.8566,2.3522;Bureau=Lyon;Annecy`. Chaque élément est `Nom=lat,lon`, `Nom=Commune` ou
`Commune`. Ces lieux ne sont pas écrits dans le fichier et ne se retirent pas depuis Ion.

La commune est cherchée par le géocodeur d'Open-Meteo, qui prend la plus peuplée en cas
d'homonymes ; pour un lieu précis (la maison), donnez plutôt ses coordonnées (clic droit sur
Google Maps ou OpenStreetMap).

## Objets

`meteo.<nom>` par lieu (nom en minuscules sans accents : *Chez Mamie* → `meteo.chez-mamie`), et
`meteo.lieux` qui liste les lieux.

| Capacité | Attributs |
| --- | --- |
| `temperature`, `humidity` | du catalogue : température (°C) et humidité (%) actuelles |
| `x-meteo.now` | `condition` (voir plus bas), `label` (« Pluie faible »…), `code` (WMO), `feels_like` (°C), `precipitation` (mm sur 15 min), `raining`, `day`, `clouds` (%), `pressure` (hPa), `wind`, `gusts` (km/h), `wind_dir` (°), `uv` |
| `x-meteo.rain` | `next_hour` (pluie attendue dans l'heure), `next_hour_mm`, `starts_in` (minutes, -1 = pas de pluie), `probability` (%) |
| `x-meteo.today`, `x-meteo.tomorrow` | `condition`, `label`, `min`, `max` (°C), `precipitation` (mm), `probability` (%), `wind`, `gusts` (km/h), `uv` |
| `x-meteo.sun` | `up`, `sunrise`, `sunset` (HH:MM, heure du lieu) ; signaux `rise` et `set` au lever et au coucher |
| `x-meteo.place` | `ok` (dernière lecture réussie), `updated`, `lat`, `lon`, `label` (commune trouvée) ; commande `refresh` |

`condition` vaut `clear`, `mostly-clear`, `partly-cloudy`, `cloudy`, `fog`, `drizzle`,
`freezing-drizzle`, `rain`, `freezing-rain`, `snow`, `showers`, `snow-showers`, `thunderstorm`,
`hail` ou `unknown`.

La pluie dans l'heure vient des prévisions au quart d'heure (AROME en France), précises à
l'échelle d'une commune mais pas d'une rue. Les signaux `x-meteo.sun.rise` et `set` sont émis à
30 secondes près.

## Exemples d'automatisations

Fermer les volets quand le vent dépasse 60 km/h :

```json
{
  "id": "volets-vent",
  "name": "Vent fort : fermer les volets",
  "nodes": [
    {"id": "t", "type": "trigger.attr", "params": {"dev": "meteo.maison", "attr": "x-meteo.now.gusts"}},
    {"id": "c", "type": "logic.compare", "params": {"op": ">", "b": 60}},
    {"id": "si", "type": "flow.if"},
    {"id": "a", "type": "action.call", "params": {"dev": "zigbee.volet-salon", "cmd": "cover.close"}}
  ],
  "links": [
    {"from": "t.out", "to": "si.in"}, {"from": "t.value", "to": "c.a"},
    {"from": "c.result", "to": "si.cond"}, {"from": "si.then", "to": "a.in"}
  ]
}
```

Allumer la lumière du jardin au coucher du soleil :

```json
{
  "id": "jardin-coucher",
  "name": "Coucher du soleil : lumière du jardin",
  "nodes": [
    {"id": "t", "type": "trigger.signal", "params": {"dev": "meteo.maison", "sig": "x-meteo.sun.set"}},
    {"id": "a", "type": "action.call", "params": {"dev": "tuya.jardin", "cmd": "onoff.on"}}
  ],
  "links": [{"from": "t.out", "to": "a.in"}]
}
```

Prévenir qu'il va pleuvoir : `trigger.attr` sur `x-meteo.rain.next_hour` avec `to: true`.

## Pas fait

- Vigilance Météo-France (orange, rouge) : son API demande un compte sur portail-api.meteofrance.fr.
- Prévisions heure par heure au-delà de l'heure qui vient, qualité de l'air, pollens.
