import type { Device, NodeInfo, TypeDecl } from './api'

/** Icon and label of each connector kind, as nodes announce it. */
const kinds: Record<string, [string, string]> = {
  zigbee: ['⬡', 'Zigbee'],
  tuya: ['☁', 'Tuya'],
  sonos: ['♫', 'Sonos'],
  firetv: ['▶', 'Fire TV'],
  bbox: ['⇅', 'Bbox'],
  deco: ['⌂', 'Deco'],
  meteo: ['☀', 'Météo'],
  camera: ['◙', 'Caméras'],
  sim: ['⚙', 'Simulateur'],
  esp32: ['◧', 'ESP32'],
  matter: ['◈', 'Matter'],
  mqtt: ['⇄', 'MQTT'],
  zwave: ['≋', 'Z-Wave'],
  host: ['▤', 'Machine'],
  wireguard: ['⛨', 'WireGuard'],
}

export function kindOf(n: Pick<NodeInfo, 'kind'>): [string, string] {
  return kinds[n.kind ?? ''] ?? ['▣', n.kind || 'inconnu']
}

export type AttrInfo = { path: string; cap: string; name: string; decl?: TypeDecl; value: unknown }

export const capLabel: Record<string, string> = {
  onoff: 'Marche',
  level: 'Niveau',
  color: 'Couleur',
  cover: 'Volet',
  lock: 'Serrure',
  thermostat: 'Thermostat',
  temperature: 'Température',
  humidity: 'Humidité',
  illuminance: 'Luminosité',
  motion: 'Mouvement',
  contact: 'Ouverture',
  power: 'Puissance',
  battery: 'Batterie',
  button: 'Bouton',
  link: 'Liaison',
  media: 'Lecture',
  volume: 'Volume',
  camera: 'Caméra',
  'x-camera.cameras': 'Caméras',
  'x-sonos.group': 'Groupe Sonos',
  'x-sonos.favorite': 'Favori Sonos',
  'x-bbox.presence': 'Présence',
  'x-bbox.device': 'Box',
  'x-bbox.wan': 'Internet',
  'x-bbox.lan': 'Réseau local',
  'x-deco.presence': 'Présence',
  'x-deco.device': 'Deco',
  'x-deco.wan': 'Internet',
  'x-deco.lan': 'Réseau local',
  'x-firetv.app': 'Application',
  'x-firetv.remote': 'Télécommande',
  'x-firetv.adb': 'Liaison Fire TV',
  'x-tuya.cloud': 'Cloud Tuya',
  'x-tuya.dp': 'Réglages Tuya',
  'x-zigbee.node': 'Zigbee',
  'x-zwave.node': 'Z-Wave',
  'x-zwave.controller': 'Contrôleur Z-Wave',
  'x-meteo.now': 'Météo actuelle',
  'x-meteo.rain': 'Pluie dans l’heure',
  'x-meteo.today': 'Aujourd’hui',
  'x-meteo.tomorrow': 'Demain',
  'x-meteo.sun': 'Soleil',
  'x-meteo.place': 'Lieu',
  'x-meteo.places': 'Lieux météo',
  'x-host.system': 'Système',
  'x-host.cpu': 'Processeur',
  'x-host.memory': 'Mémoire',
  'x-host.disk': 'Disque',
  'x-host.network': 'Réseau',
  'x-host.alert': 'Alertes',
  'x-wireguard.server': 'Serveur VPN',
  'x-wireguard.peers': 'Tunnels',
  'x-wireguard.peer': 'Tunnel VPN',
}

const attrLabel: Record<string, string> = {
  'x-host.system.hostname': 'Nom de la machine',
  'x-host.system.os': 'Système',
  'x-host.system.arch': 'Architecture',
  'x-host.system.kernel': 'Noyau',
  'x-host.system.ip': 'Adresse IP',
  'x-host.system.iface': 'Interface réseau',
  'x-host.system.cpus': 'Cœurs',
  'x-host.system.uptime': 'Allumée depuis',
  'x-host.cpu.usage': 'Processeur utilisé',
  'x-host.cpu.load1': 'Charge 1 min',
  'x-host.cpu.load5': 'Charge 5 min',
  'x-host.cpu.load15': 'Charge 15 min',
  'x-host.memory.usage': 'Mémoire utilisée',
  'x-host.memory.used': 'Mémoire occupée',
  'x-host.memory.total': 'Mémoire totale',
  'x-host.memory.swap': 'Swap utilisé',
  'x-host.disk.usage': 'Disque utilisé',
  'x-host.disk.free': 'Disque libre',
  'x-host.disk.total': 'Taille du disque',
  'x-host.disk.path': 'Point de montage',
  'x-host.network.rx': 'Débit reçu',
  'x-host.network.tx': 'Débit envoyé',
  'x-wireguard.server.up': 'Interface active',
  'x-wireguard.server.interface': 'Interface',
  'x-wireguard.server.public_key': 'Clé publique',
  'x-wireguard.server.listen_port': 'Port UDP',
  'x-wireguard.server.address': 'Adresse dans le tunnel',
  'x-wireguard.server.endpoint': 'Adresse publique',
  'x-wireguard.server.tunnels': 'Tunnels',
  'x-wireguard.server.enabled': 'Tunnels actifs',
  'x-wireguard.server.connected': 'Connexions en cours',
  'x-wireguard.server.rx': 'Reçu',
  'x-wireguard.server.tx': 'Envoyé',
  'x-wireguard.server.error': 'Erreur',
  'x-wireguard.peers.names': 'Noms des tunnels',
  'x-wireguard.peer.name': 'Nom',
  'x-wireguard.peer.ip': 'Adresse dans le tunnel',
  'x-wireguard.peer.public_key': 'Clé publique',
  'x-wireguard.peer.enabled': 'Activé',
  'x-wireguard.peer.connected': 'Connecté',
  'x-wireguard.peer.handshake': 'Dernière poignée de main',
  'x-wireguard.peer.endpoint': 'Adresse du client',
  'x-wireguard.peer.rx': 'Reçu',
  'x-wireguard.peer.tx': 'Envoyé',
  'x-wireguard.peer.managed': 'Dans la configuration',
  'camera.online': 'Joignable',
  'camera.streaming': 'Lecture en cours',
  'camera.viewers': 'Spectateurs',
  'camera.codec': 'Codec',
  'camera.width': 'Largeur',
  'camera.height': 'Hauteur',
  'camera.snapshot': 'Instantané possible',
  'x-camera.cameras.count': 'Caméras',
  'x-camera.cameras.list': 'Liste',
  'x-camera.cameras.found': 'Trouvées sur le réseau',
  'onoff.on': 'Allumé',
  'cover.position': 'Position',
  'cover.moving': 'Mouvement',
  'lock.locked': 'Verrouillé',
  'thermostat.target': 'Consigne',
  'thermostat.mode': 'Mode',
  'motion.detected': 'Mouvement',
  'contact.open': 'Ouvert',
  'power.watts': 'Puissance',
  'power.energy': 'Énergie',
  'battery.level': 'Batterie',
  'battery.low': 'Batterie faible',
  'link.rssi': 'Signal (RSSI)',
  'link.lqi': 'Qualité (LQI)',
  'media.state': 'Lecture',
  'media.title': 'Titre',
  'media.artist': 'Artiste',
  'media.album': 'Album',
  'media.art': 'Pochette',
  'media.source': 'Source',
  'volume.value': 'Volume',
  'volume.muted': 'Muet',
  'x-sonos.group.coordinator': 'Coordinateur du groupe',
  'x-bbox.presence.home': 'À la maison',
  'x-bbox.presence.connected': 'Connecté au réseau',
  'x-bbox.presence.wifi': 'En Wi-Fi',
  'x-bbox.presence.link': 'Type de liaison',
  'x-bbox.presence.ip': 'Adresse IP',
  'x-bbox.presence.mac': 'Adresse MAC',
  'x-bbox.presence.hostname': 'Nom réseau',
  'x-bbox.device.reachable': 'Box joignable',
  'x-bbox.device.model': 'Modèle',
  'x-bbox.device.firmware': 'Version logicielle',
  'x-bbox.device.uptime': 'Durée de marche',
  'x-bbox.device.boots': 'Redémarrages',
  'x-bbox.device.memory': 'Mémoire utilisée',
  'x-bbox.wan.online': 'Internet disponible',
  'x-bbox.wan.ip': 'IP publique',
  'x-bbox.wan.link': 'Type de ligne',
  'x-bbox.wan.rx': 'Débit descendant',
  'x-bbox.wan.tx': 'Débit montant',
  'x-bbox.wan.rx_max': 'Débit descendant max',
  'x-bbox.wan.tx_max': 'Débit montant max',
  'x-bbox.lan.hosts': 'Appareils connectés',
  'x-bbox.lan.wifi': 'Appareils en Wi-Fi',
  'x-bbox.lan.ethernet': 'Appareils en Ethernet',
  'x-zwave.node.status': 'État Z-Wave',
  'x-zwave.node.ready': 'Interrogé',
  'x-zwave.node.security': 'Sécurité',
  'x-zwave.node.firmware': 'Version logicielle',
  'x-zwave.node.node_id': 'Numéro de nœud',
  'x-zwave.controller.connected': 'Z-Wave JS joint',
  'x-zwave.controller.home_id': 'Réseau (Home ID)',
  'x-zwave.controller.state': 'Mode',
  'x-zwave.controller.dsk': 'DSK en attente de PIN',
  'x-zwave.controller.last': 'Dernier événement',
  'x-zwave.controller.nodes': 'Nœuds',
  'x-zwave.controller.driver': 'Version de zwave-js',
  'x-deco.presence.home': 'À la maison',
  'x-deco.presence.connected': 'Connecté au réseau',
  'x-deco.presence.wifi': 'En Wi-Fi',
  'x-deco.presence.guest': 'Réseau invité',
  'x-deco.presence.link': 'Type de liaison',
  'x-deco.presence.ip': 'Adresse IP',
  'x-deco.presence.mac': 'Adresse MAC',
  'x-deco.presence.hostname': 'Nom réseau',
  'x-deco.presence.deco': 'Relié à',
  'x-deco.presence.rx': 'Débit descendant',
  'x-deco.presence.tx': 'Débit montant',
  'x-deco.device.online': 'En ligne',
  'x-deco.device.model': 'Modèle',
  'x-deco.device.firmware': 'Version logicielle',
  'x-deco.device.hardware': 'Version matérielle',
  'x-deco.device.role': 'Rôle',
  'x-deco.device.ip': 'Adresse IP',
  'x-deco.device.mac': 'Adresse MAC',
  'x-deco.device.clients': 'Appareils reliés',
  'x-deco.device.cpu': 'Processeur utilisé',
  'x-deco.device.memory': 'Mémoire utilisée',
  'x-deco.device.signal_2g': 'Liaison mesh 2,4 GHz',
  'x-deco.device.signal_5g': 'Liaison mesh 5 GHz',
  'x-deco.wan.online': 'Internet disponible',
  'x-deco.wan.ip': 'IP côté Internet',
  'x-deco.wan.link': 'Type de connexion',
  'x-deco.wan.rx': 'Débit descendant',
  'x-deco.wan.tx': 'Débit montant',
  'x-deco.lan.hosts': 'Appareils connectés',
  'x-deco.lan.wifi': 'Appareils en Wi-Fi',
  'x-deco.lan.ethernet': 'Appareils en Ethernet',
  'x-deco.lan.guest': 'Appareils invités',
  'x-firetv.app.current': 'Application à l’écran',
  'x-firetv.adb.status': 'État de la liaison',
  'x-tuya.cloud.online': 'Joignable (Tuya)',
  'x-zigbee.node.present': 'Présent (Zigbee)',
  'x-meteo.now.condition': 'Temps',
  'x-meteo.now.label': 'Temps (texte)',
  'x-meteo.now.code': 'Code météo (WMO)',
  'x-meteo.now.feels_like': 'Ressenti',
  'x-meteo.now.precipitation': 'Précipitations (15 min)',
  'x-meteo.now.raining': 'Il pleut',
  'x-meteo.now.day': 'Jour',
  'x-meteo.now.clouds': 'Nébulosité',
  'x-meteo.now.pressure': 'Pression',
  'x-meteo.now.wind': 'Vent',
  'x-meteo.now.gusts': 'Rafales',
  'x-meteo.now.wind_dir': 'Direction du vent',
  'x-meteo.now.uv': 'Indice UV',
  'x-meteo.rain.next_hour': 'Pluie dans l’heure',
  'x-meteo.rain.next_hour_mm': 'Cumul dans l’heure',
  'x-meteo.rain.starts_in': 'Pluie dans (min)',
  'x-meteo.rain.probability': 'Probabilité de pluie',
  'x-meteo.today.condition': 'Temps du jour',
  'x-meteo.today.label': 'Temps du jour (texte)',
  'x-meteo.today.min': 'Minimale du jour',
  'x-meteo.today.max': 'Maximale du jour',
  'x-meteo.today.precipitation': 'Pluie du jour',
  'x-meteo.today.probability': 'Probabilité de pluie du jour',
  'x-meteo.today.wind': 'Vent max du jour',
  'x-meteo.today.gusts': 'Rafales max du jour',
  'x-meteo.today.uv': 'UV max du jour',
  'x-meteo.tomorrow.condition': 'Temps de demain',
  'x-meteo.tomorrow.label': 'Temps de demain (texte)',
  'x-meteo.tomorrow.min': 'Minimale de demain',
  'x-meteo.tomorrow.max': 'Maximale de demain',
  'x-meteo.tomorrow.precipitation': 'Pluie de demain',
  'x-meteo.tomorrow.probability': 'Probabilité de pluie demain',
  'x-meteo.tomorrow.wind': 'Vent max demain',
  'x-meteo.tomorrow.gusts': 'Rafales max demain',
  'x-meteo.tomorrow.uv': 'UV max demain',
  'x-meteo.sun.up': 'Soleil levé',
  'x-meteo.sun.sunrise': 'Lever du soleil',
  'x-meteo.sun.sunset': 'Coucher du soleil',
  'x-meteo.place.ok': 'Prévisions à jour',
  'x-meteo.place.updated': 'Mis à jour',
  'x-meteo.place.lat': 'Latitude',
  'x-meteo.place.lon': 'Longitude',
  'x-meteo.place.label': 'Commune',
  'x-meteo.places.count': 'Nombre de lieux',
  'x-meteo.places.list': 'Lieux',
}

const cmdLabel: Record<string, string> = {
  'onoff.on': 'Allumer',
  'onoff.off': 'Éteindre',
  'onoff.toggle': 'Basculer',
  'level.set': 'Régler le niveau',
  'color.set': 'Régler la couleur',
  'cover.open': 'Ouvrir',
  'cover.close': 'Fermer',
  'cover.stop': 'Arrêter',
  'cover.set': 'Régler la position',
  'lock.lock': 'Verrouiller',
  'lock.unlock': 'Déverrouiller',
  'thermostat.set': 'Régler le thermostat',
  'media.play': 'Lecture',
  'media.pause': 'Pause',
  'media.toggle': 'Lecture / pause',
  'media.stop': 'Arrêter la lecture',
  'media.next': 'Piste suivante',
  'media.previous': 'Piste précédente',
  'volume.set': 'Régler le volume',
  'volume.step': 'Monter ou baisser le volume',
  'volume.mute': 'Couper le son',
  'volume.unmute': 'Remettre le son',
  'x-sonos.favorite.play': 'Jouer un favori',
  'x-sonos.group.join': 'Rejoindre un groupe',
  'x-sonos.group.leave': 'Quitter le groupe',
  'x-bbox.device.reboot': 'Redémarrer la box',
  'x-deco.device.reboot': 'Redémarrer ce Deco',
  'x-firetv.app.launch': 'Lancer une application',
  'x-firetv.remote.key': 'Touche de télécommande',
  'x-firetv.remote.text': 'Saisir un texte',
  'x-meteo.place.refresh': 'Actualiser la météo',
  'x-meteo.places.add': 'Ajouter un lieu météo',
  'x-meteo.places.remove': 'Retirer un lieu météo',
}

const signalLabel: Record<string, string> = {
  'button.press': 'Appui sur un bouton',
  'lock.jammed': 'Serrure bloquée',
  'x-bbox.lan.joined': 'Un appareil arrive sur le réseau',
  'x-bbox.lan.left': 'Un appareil quitte le réseau',
  'x-deco.lan.joined': 'Un appareil arrive sur le réseau',
  'x-deco.lan.left': 'Un appareil quitte le réseau',
  'x-meteo.sun.rise': 'Lever du soleil',
  'x-meteo.sun.set': 'Coucher du soleil',
}

export type MemberKind = 'attrs' | 'cmds' | 'signals'
export type Member = { path: string; cap: string; label: string }

export function memberLabel(kind: MemberKind, path: string) {
  if (kind === 'attrs') return labelOf(path)
  const known = (kind === 'cmds' ? cmdLabel : signalLabel)[path]
  if (known) return known
  const i = path.lastIndexOf('.')
  return `${capLabel[path.slice(0, i)] ?? path.slice(0, i)} : ${path.slice(i + 1)}`
}

/** What a device declares, grouped by capability; vendor capabilities come last. */
export function membersOf(d: Device | undefined, kind: MemberKind): { cap: string; label: string; items: Member[] }[] {
  return Object.entries(d?.caps ?? {})
    .map(([cap, decl]) => ({
      cap,
      label: capLabel[cap] ?? cap,
      items: Object.keys(decl[kind] ?? {})
        .map((name) => ({ path: `${cap}.${name}`, cap, label: memberLabel(kind, `${cap}.${name}`) }))
        .sort((a, b) => a.label.localeCompare(b.label)),
    }))
    .filter((g) => g.items.length > 0)
    .sort((a, b) => capRank(a.cap) - capRank(b.cap) || a.label.localeCompare(b.label))
}

/** Presence first, catalogue capabilities next, then vendor settings and link diagnostics. */
function capRank(cap: string) {
  if (cap === 'x-bbox.presence' || cap === 'x-deco.presence') return 0
  if (!cap.startsWith('x-')) return cap === 'link' || cap === 'battery' ? 2 : 1
  return /^x-(tuya\.cloud|zigbee\.node|firetv\.adb)$/.test(cap) ? 4 : 3
}

/** Name shown for a device; connectors may leave it out. */
export function deviceName(d: Device) {
  return d.name?.trim() || d.id
}

/** Tells apart devices with the same name: connector, model, network address. */
export function deviceDetail(d: Device) {
  const s = d.state
  const ip =
    s?.['x-bbox.presence.ip'] || s?.['x-bbox.presence.mac'] || s?.['x-deco.presence.ip'] || s?.['x-deco.presence.mac'] || s?.['x-deco.device.ip']
  return [nodesOf(d).join(' + '), d.model && d.model !== 'Device' ? d.model : '', ip].filter(Boolean).join(' · ')
}

/** Connectors that bring a part of the object (one, unless several connectors see the same device). */
export function nodesOf(d: Device): string[] {
  if (!d.members?.length) return [d.node]
  return [...new Set(d.members.filter((m) => m.present).map((m) => m.node))]
}

/** An object is online when one of its connectors is. */
export function isOnline(d: Device, nodes: Record<string, { online: boolean } | undefined>, unknown = false) {
  return nodesOf(d).some((n) => nodes[n]?.online ?? unknown)
}

/** The object a technical device id belongs to (itself when it is not merged). */
export function objectOf(devices: Record<string, Device>, id: string): Device | undefined {
  return devices[id] ?? Object.values(devices).find((d) => d.members?.some((m) => m.id === id))
}

const plain = (s: string) => s.normalize('NFD').replace(/[\u0300-\u036f]/g, '').toLowerCase()

/** True when every word typed is found in one of the texts (accents and case ignored). */
export function matches(query: string, ...texts: (string | undefined)[]) {
  const hay = plain(texts.filter(Boolean).join(' '))
  return plain(query).split(/\s+/).every((w) => hay.includes(w))
}

export function labelOf(path: string) {
  if (attrLabel[path]) return attrLabel[path]
  const [cap, name] = [path.slice(0, path.lastIndexOf('.')), path.slice(path.lastIndexOf('.') + 1)]
  return name === 'value' ? (capLabel[cap] ?? cap) : `${capLabel[cap] ?? cap} ${name}`
}

/** Every attribute of a device: declared ones, then values without declaration. */
/** A WireGuard server: its page manages the tunnels (components/WireGuard.tsx). */
export function isWireGuardServer(d?: Device) {
  return !!d?.caps?.['x-wireguard.server']
}

/** A camera: its tile and page show the picture (components/Camera.tsx). */
export function isCamera(d?: Device) {
  return !!d?.caps?.camera
}

/** Attributes for the core only: the camera endpoint holds the connector's key. */
const HIDDEN = new Set(['camera.endpoint'])

export function attrsOf(d: Device): AttrInfo[] {
  const out: AttrInfo[] = []
  const seen = new Set<string>()
  for (const [cap, decl] of Object.entries(d.caps ?? {}).sort(([a], [b]) => a.localeCompare(b))) {
    for (const [name, t] of Object.entries(decl.attrs ?? {}).sort(([a], [b]) => a.localeCompare(b))) {
      const path = `${cap}.${name}`
      seen.add(path)
      if (HIDDEN.has(path)) continue
      out.push({ path, cap, name, decl: t, value: d.state?.[path] })
    }
  }
  for (const [path, value] of Object.entries(d.state ?? {})) {
    if (seen.has(path) || HIDDEN.has(path)) continue
    const i = path.lastIndexOf('.')
    out.push({ path, cap: path.slice(0, i), name: path.slice(i + 1), value })
  }
  return out
}

export function isNumeric(a: AttrInfo) {
  return a.decl ? ['int', 'float', 'duration'].includes(a.decl.type) : typeof a.value === 'number'
}

export function formatValue(v: unknown, decl?: TypeDecl, path?: string) {
  if (v === undefined || v === null) return '–'
  if (typeof v === 'boolean') {
    switch (path) {
      case 'onoff.on':
        return v ? 'allumé' : 'éteint'
      case 'motion.detected':
        return v ? 'détecté' : 'calme'
      case 'contact.open':
        return v ? 'ouvert' : 'fermé'
      case 'lock.locked':
        return v ? 'verrouillé' : 'ouvert'
      case 'x-bbox.presence.home':
      case 'x-deco.presence.home':
        return v ? 'présent' : 'absent'
      case 'x-meteo.sun.up':
        return v ? 'levé' : 'couché'
      case 'x-meteo.now.day':
        return v ? 'jour' : 'nuit'
      case 'x-bbox.presence.connected':
      case 'x-deco.presence.connected':
      case 'x-wireguard.peer.connected':
        return v ? 'connecté' : 'déconnecté'
      case 'x-wireguard.server.up':
        return v ? 'active' : 'arrêtée'
    }
    return v ? 'oui' : 'non'
  }
  if (typeof v === 'number' && decl?.type === 'time') return new Date(v).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' })
  if (typeof v === 'number' && decl?.type === 'duration' && decl.unit === 's' && v >= 60) {
    const d = Math.floor(v / 86400), h = Math.floor((v % 86400) / 3600), m = Math.floor((v % 3600) / 60)
    return d ? `${d} j ${h} h` : h ? `${h} h ${m} min` : `${m} min`
  }
  if (typeof v === 'number' && path === 'x-meteo.rain.starts_in' && v < 0) return 'pas de pluie prévue'
  if (typeof v === 'number') {
    const s = Number.isInteger(v) ? String(v) : v.toLocaleString('fr-FR', { maximumFractionDigits: 1 })
    return decl?.unit ? `${s} ${decl.unit}` : s
  }
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}

/** Attribute shown in big on a device tile. */
export function mainAttr(d: Device): string | undefined {
  // network presence last: on an object merged with its Bbox or Deco view, the home-automation state comes first
  const order = ['temperature.value', 'onoff.on', 'cover.position', 'lock.locked', 'thermostat.target', 'motion.detected', 'contact.open', 'power.watts', 'humidity.value', 'illuminance.value', 'level.value', 'x-bbox.presence.home', 'x-deco.presence.home', 'camera.online', 'x-camera.cameras.count', 'x-host.cpu.usage', 'x-wireguard.server.connected', 'x-wireguard.peer.connected']
  return order.find((p) => p in (d.state ?? {}) || hasAttr(d, p)) ?? Object.keys(d.state ?? {})[0]
}

export function hasAttr(d: Device, path: string) {
  const i = path.lastIndexOf('.')
  return !!d.caps?.[path.slice(0, i)]?.attrs?.[path.slice(i + 1)]
}

export function deviceIcon(d: Device) {
  const c = d.caps ?? {}
  if (c.camera) return '◙'
  if (c['x-camera.cameras']) return '◙'
  if (c.thermostat) return '🌡'
  if (c.cover) return '▤'
  if (c.lock) return '🔒'
  if (c.level || c.color) return '💡'
  if (c.onoff) return '⏻'
  if (c.motion) return '◉'
  if (c.contact) return '⊟'
  if (c['x-meteo.now']) return weatherIcon(String(d.state?.['x-meteo.now.condition'] ?? ''), d.state?.['x-meteo.now.day'] !== false)
  if (c['x-meteo.places']) return '☀'
  if (c.temperature || c.humidity) return '🌡'
  if (c.button) return '◎'
  if (c.media || c.volume) return '♫'
  if (c['x-firetv.app']) return '▶'
  if (c['x-wireguard.server'] || c['x-wireguard.peer']) return '⛨'
  if (c['x-host.system']) return '▦'
  if (c['x-bbox.presence'] || c['x-deco.presence']) return '⌂'
  if (c['x-bbox.wan'] || c['x-deco.device']) return '⇅'
  return '▣'
}

export const NO_ROOM = 'Sans pièce'

/** Icon of a weather condition (x-meteo.now.condition). */
export function weatherIcon(condition: string, day = true) {
  switch (condition) {
    case 'clear':
      return day ? '☀' : '☾'
    case 'mostly-clear':
    case 'partly-cloudy':
      return day ? '⛅' : '☁'
    case 'cloudy':
      return '☁'
    case 'fog':
      return '🌫'
    case 'drizzle':
    case 'rain':
    case 'showers':
    case 'freezing-drizzle':
    case 'freezing-rain':
      return '🌧'
    case 'snow':
    case 'snow-showers':
      return '❄'
    case 'thunderstorm':
    case 'hail':
      return '⛈'
  }
  return '☀'
}
