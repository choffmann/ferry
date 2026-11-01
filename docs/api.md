# API

Alle Antworten sind JSON. Fehler haben die Form

```json
{ "error": "departure is sold out", "request_id": "7c3f1a6e-9d24-4b58-8a01-5e2f0b7c4d19" }
```

Jede Antwort trägt den Kopf `X-Request-Id`. Wird er mitgeschickt, übernimmt der
Server ihn unverändert, sonst erzeugt er eine UUID.

Verbindungen, Abfahrten und Buchungen liegen seit v0.3.0 in Postgres. Eine
angelegte Buchung überlebt damit einen Neustart. Schema und Fahrplan beschreibt
`database.md`.

## `GET /connections`

Liefert alle Verbindungen.

```json
[
  {
    "id": "FL-SO",
    "from": { "code": "FL", "name": "Flensburg" },
    "to": { "code": "SO", "name": "Sønderborg" },
    "duration_minutes": 95
  }
]
```

## `GET /connections/{id}/departures`

Liefert die Abfahrten einer Verbindung, aufsteigend nach Zeit. Der Fahrplan
umfasst sieben Tage ab dem aktuellen Tag. Abfahrten, deren Buchungsschluss
vorbei ist, stehen nicht in der Liste.

Die Abfahrtszeiten sind Ortszeiten der Häfen, der Fahrplan steht in der Zeitzone
`Europe/Berlin`. Eine Abfahrt um 06:00 bleibt eine Abfahrt um 06:00, auch in der
Woche, in der die Sommerzeit endet. Findet der Prozess die Zeitzone nicht, startet
er nicht.

Parameter `from`, optional: Zeitstempel nach RFC3339. Abfahrten davor werden
weggelassen. Ein unlesbarer Wert ergibt `400`. Ein Wert in der Vergangenheit
holt keine abgefahrenen Verbindungen zurück.

```json
[
  {
    "id": "FL-SO-2026-09-29T06",
    "connection_id": "FL-SO",
    "departs_at": "2026-09-29T06:00:00+02:00",
    "capacity": 40,
    "booked": 0
  }
]
```

## Der Zustand einer Buchung

Seit v0.4.0 wird eine Buchung nicht mehr im Zuge der Anfrage abgerechnet. Sie
durchläuft drei Zustände.

| Status | Bedeutung |
|---|---|
| `pending` | angelegt, die Zahlung steht noch aus |
| `confirmed` | die Zahlung wurde genehmigt |
| `failed` | die Zahlung wurde abgelehnt |

`POST /bookings` legt die Buchung als `pending` an und antwortet sofort. Den Weg
weiter geht der Worker, ein zweiter Prozess desselben Binaries, gestartet mit
`ferry worker`. Er nimmt sich die offenen Buchungen vor, fragt für jede den
Zahlungsdienst und schreibt das Ergebnis zurück. Aus `pending` wird damit
`confirmed` oder `failed`. Den Zahlungsdienst beschreibt `payments.md`.

Die Plätze sind schon mit dem `201` reserviert. `booked` der Abfahrt steigt
also, solange die Buchung noch offen ist. Eine ausgebuchte Abfahrt bleibt
ausgebucht, während der Worker die Zahlungen klärt. Erst mit `failed` werden die
Plätze wieder freigegeben. Eine bestätigte Buchung behält sie.

Antwortet der Zahlungsdienst nicht, bleibt die Buchung `pending`. Ein Ausfall
des Dienstes erzeugt keine fehlgeschlagenen Buchungen, er schiebt die
Entscheidung nur auf. Läuft gar kein Worker, bleiben die Buchungen ebenfalls
offen.

## `POST /bookings`

Legt eine Buchung an.

```json
{ "departure_id": "FL-SO-2026-09-29T06", "passengers": 2 }
```

`passengers` liegt zwischen 1 und 9.

Der Buchungsschluss liegt 15 Minuten vor der Abfahrt. Danach nimmt die Abfahrt
keine Buchung mehr an, auch nicht mit eingeschalteter Überbuchung.

| Status | Bedeutung |
|---|---|
| `201` | angelegt, die Buchung steht als `pending` im Körper |
| `400` | Körper unlesbar oder Werte außerhalb des Erlaubten |
| `404` | die Abfahrt gibt es nicht |
| `409` | die Abfahrt ist ausgebucht (`departure is sold out`) oder der Buchungsschluss ist vorbei (`departure is closed for booking`) |

```json
{
  "id": "bk-000001",
  "departure_id": "FL-SO-2026-09-29T06",
  "passengers": 2,
  "amount_cents": 2500,
  "status": "pending",
  "created_at": "2026-09-29T11:17:00Z"
}
```

`amount_cents` ist der Preis der Buchung, 1250 Cent je Person. Er wird beim
Anlegen berechnet und ändert sich danach nicht. Der Worker nennt ihn dem
Zahlungsdienst.

## `GET /bookings/{id}`

Liefert eine Buchung, oder `404`.

Die Antwort hat dieselbe Form wie die von `POST /bookings`. Zwei Felder kommen
erst mit der Entscheidung des Workers hinzu und fehlen vorher:

| Feld | Wann |
|---|---|
| `payment_ref` | bei `confirmed`, die Referenz der Zahlung |
| `failure_reason` | bei `failed`, der Grund der Ablehnung |

```json
{
  "id": "bk-000001",
  "departure_id": "FL-SO-2026-09-29T06",
  "passengers": 2,
  "amount_cents": 2500,
  "status": "confirmed",
  "payment_ref": "pay-1c8f0d3a-5b47-4e92-9a61-0f3d7c2b8e54",
  "created_at": "2026-09-29T11:17:00Z"
}
```

## `GET /bookings/{id}/ticket`

Liefert den Bordausweis der Buchung als `application/pdf`. Die Datei kommt aus
der Ablage in `TICKETS_DIR`, nicht aus einer Vorlage; wie sie dorthin gelangt,
beschreibt `docs/tickets.md`.

| Status | Bedeutung |
|---|---|
| `200` | der Bordausweis als PDF |
| `404` | die Buchung gibt es nicht |
| `409` | die Buchung steht auf `pending` oder `failed` (`boarding pass is available only for a confirmed booking`) |
| `500` | die Buchung ist `confirmed`, die Datei fehlt aber in der Ablage, siehe `docs/tickets.md` |

Bei `pending` lohnt sich ein zweiter Versuch, sobald der Worker die Buchung
abgerechnet hat.

## Betriebsendpunkte

| Endpunkt | Antwort |
|---|---|
| `GET /` | Startseite in HTML mit Build-Informationen und Erreichbarkeit der Dienste |
| `GET /healthz` | `200`, solange der Prozess läuft |
| `GET /readyz` | `200` wenn bereit, sonst `503` |
| `GET /version` | Version, Git-SHA und Build-Zeit |

`/readyz` prüft dreierlei, in dieser Reihenfolge: zuerst, ob der Prozess auf
`SIGTERM` bereits mit dem Herunterfahren begonnen hat, dann den
Bereitschaftsschalter der Chaos-Schnittstelle, dann die Verbindung zur
Datenbank. Läuft das Herunterfahren bereits, steht im Feld `status` der Wert
`shutting down`, unabhängig vom Zustand der beiden anderen Prüfungen.
Antwortet die Datenbank nicht, steht im Feld `status` der Wert `database
unreachable`. `/healthz` bleibt von allen dreien unberührt, es sagt nur, dass
der Prozess lebt.

```json
{ "version": "v0.2.0", "commit": "1a2b3c4", "build_time": "2026-10-09T08:00:00Z" }
```

Die drei Werte stammen aus dem Build und werden über `-ldflags` gesetzt. Ein Binary,
das ohne sie übersetzt wurde, liefert drei leere Felder und schreibt beim Start eine
Warnung ins Log.

Die Startseite unter `/` ist für Menschen gedacht. Sie zeigt dieselben drei Werte
wie `/version` und fragt bei jedem Aufruf die Datenbank sowie den Zahlungsdienst
ab. Für den Zahlungsdienst liest `ferry serve` die Variable `PAYMENTS_URL` und
ruft dort `/healthz` auf. Ist sie nicht gesetzt, steht in der Zeile `not
configured`. Die Seite antwortet immer mit `200`, ein nicht erreichbarer Dienst
erscheint als `unreachable`, der genaue Fehler steht im Log. `/readyz` bleibt
davon unberührt und prüft den Zahlungsdienst nicht.

## `GET /admin/config`

Liegt hinter demselben Bearer-Token wie die Chaos-Schnittstelle:
`Authorization: Bearer <ADMIN_TOKEN>`, sonst `401`.

Die Antwort nennt die Version des Prozesses und, für jede Variable, den Wert,
mit dem er tatsächlich läuft, sowie die Quelle dieses Werts.

```json
{
  "version": { "version": "v0.5.0", "commit": "1a2b3c4", "build_time": "2026-10-09T08:00:00Z" },
  "config": {
    "port": { "value": 8080, "source": "default" },
    "tickets_dir": { "value": "/var/lib/ferry/tickets", "source": "env" },
    "database_url": { "value": "postgres://ferry:***@db:5432/ferry?sslmode=disable", "source": "env" },
    "admin_token": { "value": "set", "source": "env" },
    "payments_url": { "value": "http://payments:8081", "source": "env" }
  }
}
```

`source` steht auf `env`, wenn die Umgebung die Variable gesetzt hat, sonst auf
`default`.

Zwei Werte sind gekürzt, damit der Endpunkt selbst kein Geheimnis preisgibt:
`admin_token` erscheint nur als `set` oder `not set`, nie als der Token selbst.
Die Datenbankadresse erscheint ohne ihr Passwort.

Der Endpunkt beschreibt nur die Konfiguration dieses Prozesses. `payments_url`
ist die Adresse, die `ferry serve` für die Startseite abfragt. Ob der Worker
dieselbe Adresse verwendet, lässt sich hier nicht ablesen. Er hat keinen
HTTP-Server und bietet folglich auch kein `/admin/config` an.
