<img src="assets/icon.svg" width="64" height="64" alt="">

# Geoguesser

Work out where a sound was heard from the aircraft in it. A propeller's hum
falls in pitch as it passes, and exactly how depends on where you stand. With
the flights of the last six hours, that is enough to find the spot. The idea is
from [colsto's video](https://www.youtube.com/watch?v=UytYrhYLOKI).

It covers New Jersey, New York City, the lower Hudson Valley and Long Island.

## Run

Needs Go 1.27.3 or later. The window is native, made with
[MyGo](https://github.com/egoist/mygo).

```sh
go run .            # the app; it collects flights while open
go run . collect    # collect without a window, to fill the six hours
go run . bench      # measure the solver on simulated recordings
go test ./...
```

The app and `collect` can run together: one polls the feed and the other reads
its files. Flights, terrain and map tiles are kept in
`~/.local/share/geoguesser` (or `$GEOGUESSER_DATA`).

- **New round** hides a spot and simulates what it heard of real flights from
  the last six hours. The solver races you.
- **Record here** listens through the microphone for up to an hour, then
  looks for you. Choose the microphone beside it. It works indoors:
  put the microphone by a window, keep the room quiet, and let it run. The
  computer is kept awake meanwhile, but closing the lid may end the recording. Only
  recordings made in the app are accepted: with live flights, taking any file
  would let people be located from their calls and videos.

  Once you mark where you were, it lists what passed you and whether the
  recording picked it up.

The latest recording is kept in `last-recording` in the data folder, on this
computer only, until the next one replaces it. Where it was made is not kept.
Delete the folder to be rid of it. Within six hours,
`go run . last -lat LAT -lon LON` checks it against where you were.

## How it works

- `internal/flights` polls adsb.fi every 3 seconds and keeps 6 hours.
- `internal/weather` gets the temperature, wind and humidity aloft from Open-Meteo, for
  points spread over the region and never for where you are. Without it the
  usual air of the season is assumed, and answers are less exact.
- `internal/sound` models the Doppler curve a spot hears, simulates recordings,
  and measures spectrograms.
- `internal/solver` tries about 600,000 spots on a 200 m grid around every
  propeller aircraft and a 300 m grid around every low jet, then refines the best
  against all flights at once. Propellers are found by a low hum with harmonics,
  jets by a lone note between 220 and 640 Hz, which only some of them make.
- `internal/game` makes rounds.

## Limits

- Real recordings are harder than simulated ones; see below. It has not been
  tried with this app's own microphone recording outdoors.
- How many jets make a note that can be followed is not known: one has been found
  in a real recording.
- An answer no better than chance is not shown.
- It needs to know when a recording was made. A second off cost up to 180 m
  below.
- One straight flight sounds the same from both sides of its path, so the answer
  may be kilometres off on the other side. The app says so when another spot fits
  nearly as well.
- An hour's recording took 6 minutes to search on 4 cores, and 2 GB of memory.

## On simulated recordings

`go run . bench` gives the solver worse flight data than the recordings are made
from, a clock that is off by some tenths of a second, and a forecast that is off
by about 1 °C and 2 m/s. Of 96 rounds, 90 were placed within
100 m and four more within 352 m. One came out 82 km off, with a runner-up that
fit nearly as well, which the app says. The last was too faint to be shown. A
quarter of the jets whine in these rounds, which is a guess.

### Indoors

`-indoors` puts the recorder behind closed windows, among mains hum, two fans, a
refrigerator and somebody talking a third of the time, and `-noise` says how loud
the room is. How well this resembles a real home has not been checked. At a noise
of 20, whole recordings of 10 minutes were compared with their own quarters: 7 of
8 were placed within 100 m, but only 17 of the 32 quarters. The rest were not
shown as answers. Even at the right spot, the ones that failed scored no better
than chance, so what helps is a longer recording, a quieter room or a better
microphone.

A real hour was recorded late at night in a room with a fan, through a webcam.
The nearest aircraft were three jets about 5 km away, and none could be made out.
The app first gave a spot 71 km off, from six faint matches that added up. Set
against flights of the wrong hours, where every answer is wrong, the same
recording did as badly. The fan was the cause: steady sounds were left slightly
brighter than noise, which over an hour adds up to a match for any slow aircraft.
With that corrected, the right hour and two wrong ones all find nothing, and
answers are now judged by how far their matches stand above chance. The webcam
cut everything below about 70 Hz, but let steady sounds through.

The comparison of 10-minute recordings above was made before this correction.
After it, 9 of 10 two-and-a-half-minute recordings came within 100 m at a noise
of 9, 9 of 10 at 20, and 2 of 10 at 40.

## On a real recording

`go run . real` checks the solver against
[an hour from a harbor camera](https://youtu.be/4CxVxuMVkMc) whose place
colsto's video gives away, with that day's flights from
[adsb.lol](https://github.com/adsblol/globe_history_2026) (ODbL). The solver was
not told the place. It was told the time, which the video gives only roughly:
that was worked out from the known place, where three aircraft agree on it to
half a second.

| Part | Best answer | Runner-up |
|---|---|---|
| Both propeller flyovers, 18 minutes | 82 m off, score 82 | 5.4 km off, score 56 |
| Third alone (King Air) | 80 m off, score 24 | 46 km off, score 23 |
| Second alone (PC-12) | 5.4 km off, score 51.3: the mirrored side | 50 m off, score 51.0 |
| The whole hour | 30 m off, score 110 | 5.5 km off, score 56 |
| First alone (a CRJ-900 jet, 90 seconds) | 296 m off, score 12 | 64 km off, score 9 |

The jet was turning as it passed, so it has no mirrored side. It cannot be heard
by ear.

With the clock a second off either way, measured with earlier versions, both
flyovers together come out 61 and 162 m off, and the third alone 158 and 162 m.
The jet alone comes out 210 and 439 m off.
Humidity itself made no clear difference here.

It is one recording, and the solver was improved while working with it, so this
is encouraging rather than a measure of accuracy.

The recording and flights are not in the repository. The command wants them in
`-data DIR` as `colsto/clip.wav` and `colsto/flights.jsonl` (see `real.go`), and
`-start 1788898649.75`.

## Data

Flights from [adsb.fi](https://adsb.fi), for personal, non-commercial use. Map
© [OpenStreetMap](https://www.openstreetmap.org/copyright) contributors.
Weather from [Open-Meteo](https://open-meteo.com) (CC BY 4.0). Elevation from [Terrain Tiles](https://registry.opendata.aws/terrain-tiles/).
Aircraft types from [Mictronics](https://github.com/Mictronics/readsb-protobuf).
