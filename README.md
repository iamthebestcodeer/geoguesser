<img src="assets/icon.svg" width="64" height="64" alt="">

# Geoguesser

Work out where a sound was heard from the aircraft in it. A propeller's hum
falls in pitch as it passes, and exactly how depends on where you stand. With
the flights of the last six hours, that is enough to find the spot. The idea is
from [colsto's video](https://www.youtube.com/watch?v=UytYrhYLOKI).

Its rounds are around New York City, New Jersey, the lower Hudson Valley and Long
Island. A recording of your own can be from anywhere.

## Download

Installers for Windows, macOS and Debian or Ubuntu are on the
[releases page](https://github.com/iamthebestcodeer/geoguesser/releases). They are
not signed, so Windows and macOS warn before the first start.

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
  computer is kept awake meanwhile, but closing the lid may end the recording.
- **Open recording** takes a sound or video file and asks when you think it was made
  and how sure you are, from one second up to a whole day. Of a
  file longer than an hour, up to four, it listens for the hour with the clearest
  aircraft and searches that, or you choose one. The app then works out the exact time
  along with the place. Dropping a file on the window does the same. With `ffmpeg`
  installed it reads nearly any kind. Look around New York and New Jersey, or
  anywhere in the world, for which the time has to be known to half an hour. Only
  locate recordings you have the right to: it can place somebody by a video.

**Settings** saves the default region, clock uncertainty, practice noise,
map traffic, call signs, trails, pitch curves and CPU budget. CPU changes
apply on the next launch and respect `GEOGUESSER_WORKERS`. The other settings
apply when saved. **Fit map** brings the visible results and your pin back
into view. During practice it keeps hidden answers private until the reveal.

The recording dialog shows local time and its UTC equivalent. Check the
time zone and start time before searching. Pixel UTC filenames and ISO
dates with explicit offsets preserve milliseconds, including time fields
with dashes in place of colons. A precise filename cannot establish whether
the recorder's clock was correct. Only select ±1 or ±5 seconds when the
true time is likely inside that window.

Once you mark where it was, it lists what passed by and whether the recording
picked it up. When several places fit about as well, all of them are shown, with
the aircraft that each rests on. **Copy** beside a place or your pin copies its
coordinates, as map sites take them.

For anything before the last six hours, and for the whole world, the flights of
that day come from [adsb.lol](https://adsb.lol)'s archive, which adds a day early
on the next. A day is about 4 GB, of which a search downloads a few hundred MB:
first where every aircraft was, every ten seconds, for the half hours in question.
Each shortlist requests detailed tracks for up to 30 aircraft. A search
with an uncertain clock can request separate shortlists for the stated
time and for possible clock corrections.
If only the day is known, the positions alone are about 1 GB. What was downloaded
is kept for the next search, up to some 2 GB.

Regional desktop searches keep one public weather response of up to
4 MiB in `regional-weather.cache` for up to seven days. Only requests
ending at least a week ago qualify. The request and response checksum
must match. Live and worldwide weather lookups bypass this cache.

The latest recording is kept in `last-recording` in the data folder, on this
computer only, until the next one replaces it. Where it was made is not kept.
Delete the folder to be rid of it. Within six hours,
`go run . last -lat LAT -lon LON` checks it against where you were.

## How it works

- `internal/flights` polls adsb.fi every 3 seconds and keeps 6 hours.
- `internal/weather` gets the temperature, wind and humidity aloft from
  Open-Meteo, for points spread over the region and never for where you are. In a
  worldwide search, it asks for the whole degrees around some 40 places the search
  has come down to. Without it the usual air of the season is assumed, and answers
  are less exact.
- `internal/sound` models the Doppler curve a spot hears, simulates recordings,
  and measures spectrograms.
- `internal/solver` samples a 400 m grid around each propeller aircraft and
  a 600 m grid around each low jet. It halves the spacing around promising
  matches and checks isolated boundary cells, then refines the best
  against all flights at once. Propellers are found by a low hum with harmonics,
  jets by a lone note between 220 and 640 Hz, which only some of them make.
- When the time is not known to the second, or the whole world is searched, the
  solver goes the other way: it first lists every pass that the sound may hold, by
  speed, distance and moment, and then has every flight say where such a pass
  would have been heard, for one clock after another. Where several agree, it looks
  closely as above. An agreement counts by how unlikely it is there: under a busy
  sky, some flights fit anything.
- `internal/game` makes rounds.

## Limits

- Real recordings are harder than simulated ones; see below. It has not been
  tried with this app's own microphone recording outdoors.
- How many jets make a note that can be followed is not known: one has been found
  in a real recording.
- An answer no better than chance is marked as only a guess.
- With the time left open, one straight flight cannot tell the time and place
  both. For a strong whine during a sharp turn, the regional solver can also
  check a shifted clock on clips up to five minutes long with over ten seconds
  and at most half an hour of uncertainty. This needs a detailed track. For
  a straight pass the regional search still uses the stated time, and
  the app says how far each 10 seconds would move the place. Two aircraft may fit in
  several places. When the runner-up fits more than 85% as well, the answer may be
  chance, and the app says that no place stands out.
- Where a single aircraft is heard, a clock that is a second off moves the answer by
  as far as the aircraft flew in it, so the computer's clock should be right.
- One straight flight sounds the same from both sides of its path, so the answer
  may be kilometres off on the other side. The app says so when another spot fits
  nearly as well.
- An hour's recording took 7 minutes to search on 4 cores, and 2 GB of memory. With
  the time open by two minutes each way it took 2 on two cores, 4 for the whole
  world, and up to 9 for a whole day.

## On simulated recordings

`go run . bench` gives the solver worse flight data than the recordings are made
from, a clock that is off by some tenths of a second, and a forecast that is off
by about 1 °C and 2 m/s. Of 96 rounds, 90 were placed within
100 m and four more within 352 m. One came out 82 km off, with a runner-up that
fit nearly as well, which the app says. The last was too faint to be shown. A
quarter of the jets whine in these rounds, which is a guess.

With the flights of 8 September 2026 from noon UTC (`-day 2026-09-08`), and a later
version, it did less well: of 24 rounds, 18 were placed within 100 m. Of the other
six, four came with runners-up that fit as well, one was marked as weak, and one
as only a guess.

With `-slack 10`, the time is stated wrong by up to 10 seconds: of 12 rounds, 7 were
placed within 100 m. With `-slack 120`, it is wrong by up to two minutes: of 12
recordings of 10 minutes, 10 were placed within 100 m. The other two were far off,
with runners-up that fit as well, which the app says.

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

## On real recordings

`go run . real` and `go run . phones` check the solver against recordings from
known places, with those days' flights from
[adsb.lol](https://github.com/adsblol/globe_history_2026) (ODbL). It is never told
the place.

### Hours

One hour is from [a harbor camera](https://youtu.be/4CxVxuMVkMc) whose place
colsto's video gives away. Two are from recorders left out in Texas for the
eclipse of 2024 by volunteers of
[Eclipse Soundscapes](https://zenodo.org/records/22051591) (CC BY 4.0;
[the other](https://zenodo.org/records/21773341)). In brackets is how well the
runner-up fit, against the best.

| Known beforehand | Harbor | Texas 172 | Texas 435 |
|---|---|---|---|
| The region, and the time to 2 minutes | 13 m (65%) | 72 m (42%) | 101 m (77%) |
| The region, and only the day | 76 m (64%) | 68 m (51%) | 101 m (97%) |
| The time to 2 minutes, anywhere in the world | 65 m (63%) | 62 m (47%) | 97 m (87%) |

The worldwide runs were made without the weather. "Only the day" left the time
open by 21 hours; the clock of the harbor hour came out right to half a second.
The region is the one above for the harbor, and a box as large in Texas.

Set against flights from two and a half hours earlier and later, where every
answer is wrong, one of the six runs found nothing. In the other five the
runner-up came to 89 to 100% of the best, so all would have been shown as places
that do not stand out.

The solver was improved while working with these three, so expect worse of others.

### A turning jet with an uncertain clock

The 90-second first harbor flyover is a single public example used during
development. The tests below move its stated start and search the NY/NJ
region within ±30 minutes, using archived traffic, terrain and regional
weather. The desktop starts from rough tracks and fetches details for the
shortlist. The figures are distances from the first guess to the published
camera location.

| Start stated late by | First turn search (bceb19e) | Refined turn (66ee9f9) | With observed winds (ef57c3e) | Joint heading fit | Latest timing error |
|---|---:|---:|---:|---:|---:|
| 12 min 15 s | 260 m | 220 m | 82 m | 20 m | 0.19 s late |
| 24 min 11 s | 275 m | 220 m | 84 m | 17 m | 0.18 s late |

The solver still marked both answers doubtful. With the original clock,
97 seconds late and 177 seconds early, the same 90-second clip gave
23 m in each case, down from 85, 96 and 96 m. All five matched aircraft address `a38237`. The full
day archive and on-demand traces give different callsigns for that address,
so the flight number is unverified. With networking disabled and incomplete
detailed tracks, the latter three searches missed by tens of kilometres.

The results depend on the cut. Replaying nine overlapping cuts from 60 to
120 seconds long with the first offset and serving detailed tracks from
the full regional archive gave seven errors of 16–47 m and two of 259
and 263 m. Before the heading fit, errors were 63–263 m. These are
repeated measurements of one event. Two other harbor clips with propellers
previously missed by 5.4 km and 63.6 km with ±10 minutes of uncertainty.

The desktop and regional `real -quick` can check the final jet fit against
[airport wind reports from Iowa Environmental Mesonet](https://mesonet.agron.iastate.edu/request/download.phtml).
The request covers a whole UTC day across NY, NJ, CT, PA and DE. It sends
no candidate coordinates, audio or time of day. The desktop caches one
response for up to seven days. At least three stations within 50 km must
have observations within half an hour. Their distance-weighted geometric
median corrects the forecast wind below 1 km, with the correction fading
to zero at 2 km. Actual wind aloft can differ from this estimate. Missing
reports or a failed request leave the forecast in use.

`go test ./internal/solver -run TestJetWindSweep -v` checks 24 synthetic
passes with different headings, heights, pitches, speeds and winds. With
accurate tracks and wind, seven landed within 50 m and all 12 within
100 m (34 m median). With delayed velocity reports and a 1 m/s wind
error, none landed within 50 m and four within 100 m (130 m median). These simulations use a single aircraft and the solver's own
sound model.

When no pair of flights agrees, the solver checks whether a turn explains
most of a strong pitch sweep. It checks reported headings against successive
positions, searches plausible ranges and emission times, and repeats the
search on detailed tracks. When headings repeatedly disagree with the
positions, the solver fits adjacent headings together. On a circular
arc, the direction between two fixes bisects their headings. The fit
balances that constraint against the reported directions and preserves
speed and climb rate. It skips long gaps and implausible motion.

For a winning turn, it samples the spectrum
around the fitted whine in 0.2 Hz steps and refines the clock between
quarter-second trials. This costs extra work and can require another
archive lookup. Straight tracks, featureless jet roar and worldwide
searches do not get this fallback.

### Phones

[Forty recordings](https://zenodo.org/records/24075029) of about a minute, made on
phones by Praveen Pathak (CC BY 4.0), each of one propeller aircraft or small jet
near Livermore, California.

#### Latest results with archived traffic

For the 17 public May 17 recordings at their published times, the regional
solver found a place within 1 km and the right aircraft somewhere in the
five guesses on every recording. **Two first choices were still over 13 km
off.** The full-track search uses the regional day archive. The desktop
normally starts with rough tracks unless it already has that day.

| Historical weather, ±5 s | Right aircraft first | First ≤100 m | First ≤500 m | First ≤1 km | Any ≤100 m | Any ≤500 m | Any ≤1 km |
|---|---:|---:|---:|---:|---:|---:|---:|
| Geoguesser c3c2a67, full tracks | 15 | 8 | 15 | 15 | 15 | 16 | 17 |
| Geoguesser c3c2a67, rough tracks first | 15 | 8 | 15 | 15 | 15 | 16 | 17 |
| Geoguesser 32ccff4, rough tracks first | 14 | 6 | 14 | 14 | 11 | 15 | 16 |
| [Dopplergeist e61260e, published](https://github.com/1337isnot1337/DOPPLERGEIST/blob/HEAD/benchmarks/LIVERMORE.md) | 14 | 3 | 9 | 12 | 14 | 15 | 16 |

“Any” counts up to five places here. Dopplergeist sometimes lists more.
The closest alternatives are correlated and the programs use different
confidence rules. Since 68fc782 the refinement stays inside the requested
±5 seconds. Earlier versions could move up to two seconds farther.

For regional clips up to five minutes long with at most ten seconds of
clock uncertainty, rough-first now screens aircraft on a sparse grid
before choosing locations. It requests detailed tracks for up to 30
aircraft scoring at least half the best amplitude and meeting the
detection threshold. The wide and fine searches use those reports
alongside remaining rough tracks. This lets the search reconsider both
sides of a flight. The old search could remain near a peak chosen from
imprecise reports. Only confirmed reports can bracket an inferred pass.
A weak flight can still miss the shortlist, and a failed lookup leaves
rough positions in use.

On the other five public days, rough-first improved from 4 to 6 first
guesses within 100 m, 11 to 12 within 500 m and 13 to 14 within 1 km
out of 22. Across the five guesses those counts went from 8 to 10,
17 to 18 and 18 to 19. First aircraft held at 13 and the correct aircraft
appeared somewhere in 18 lists, up from 17. These counts include lower
confidence alternatives.

#### Clock uncertainty

The desktop keeps milliseconds when a file supplies them. A single straight
pass can sound nearly identical a few seconds later at a different point
along the track. When strong propeller matches are within one score unit,
the solver fits position and clock together for each one. A new location
must improve the flight score by more than one unit, retain support across
the clip and beat the original guess when checked against all traffic.
The search stays within the requested uncertainty. This cannot establish
the true recorder offset for every pass.

First guesses within 1 km on the same 17 recordings, rough tracks first:

| Stated time | Allowed error | 0749a12 | c3c2a67 |
|---|---:|---:|---:|
| Published | ±5 s | 15 | 15 |
| 3 s early | ±5 s | 9 | 12 |
| 3 s late | ±5 s | 11 | 12 |
| Published | ±10 s | 13 | 13 |
| 4.5 s early | ±10 s | 9 | 10 |
| 4.5 s late | ±10 s | 9 | 10 |

Within 100 m, first guesses went from zero to two at three seconds early
and from zero to one at three seconds late. At ±10 s, the tightest setting
in v0.1.1, some individual misses grew. For example, one early
first guess moved from 414 to 914 m off. The other five public days
retained their aggregate accuracy at their published timestamps.

#### Earlier improvements

At 32ccff4, compared with 501bead, the number of recordings with a listed place
within 100 m rose from **9 to 15** on full tracks, **8 to 11** with rough
tracks first, and **6 to 8** on 22 recordings from the other five days
(rough first). First choices and the 500 m and 1 km hit counts held on
all three sets. On May 17 with seasonal air, 100 m coverage went from
8 to 10. Moving the stated clocks by three seconds early or late held at
4 and 2 respectively. The tightest distances depend heavily on timing.

For a clear propeller match on a short recording, the solver reuses the
spectrogram to check up to 16 harmonics. It separately follows the
strongest lines and the upper harmonics omitted from the broad search.
For one flight it also tests displacement along the track as the clock
moves within the requested bounds. Each proposed location must still
match the leading aircraft and pass the ordinary rival score threshold.
At most two local fits can replace weaker or repeated guesses. When the
list already contains three strong alternatives for that flight, only
one slot can change. This keeps more of the competing flight paths and
clock offsets, though a useful mirror location can still be lost.
The first choice cannot change in this step.

- R17 gained a place 64 m away by checking directly under the aircraft.
- R36 had many plausible flights. Where a secondary aircraft has two
  guesses, the solver can instead use one slot for another strong match.
  Its changing pitch must predict alternating five-second blocks better
  than a constant pitch in both directions. This put the correct aircraft
  fifth, 694 m away. The same improvement did not hold with shifted times.
- R57 had no aircraft reports for the correct flight during the clip.
  Two reports 138 seconds apart bracketed it. The solver checked a
  constant-velocity path between them and found two plausible sides,
  482 m and 4.4 km away. These guesses are marked as interpolated.
  Only gaps up to three minutes with compatible endpoint velocities
  qualify. Inferred passes cannot win first place or take more than two
  alternative slots. A turn inside the gap could invalidate both places.

At 32ccff4 the six simulated New York rounds described below kept 2/6 first
within 1 km. With full tracks, shifting the May 17 times three seconds
early or late gave 10 and 11 first places within 1 km and 15 and 16
anywhere in the list. Seasonal air gave 11 first and 16 anywhere.
These small sets were used in development. None measures accuracy on
unseen recordings.

#### Desktop speed

At b54d0c6, 18 nearly full-day searches took **22.53 s** in total, down
from **56.32 s** at 047dcbd (2.50×). Median per-clip elapsed time went
from 3.31 to 1.29 s. Median peak resident memory rose from 339 to 354 MiB.
Wide searches index flights by time, skip passes too weak to vote and
share each detailed flight path among nearby guesses.

These were separate CLI launches in alternating order on the May 17
clips, with cached regional full tracks, seasonal air and the stated
time moved to noon UTC. Use `phones -weather=false -slack 43000 -all`
with `-only` for each case and `-late` equal to noon minus the start in
seconds. This keeps the traffic window within one archived day. Every
printed guess matched after removing timings. A day-wide search can
still be wrong by kilometres, especially for one aircraft. At ±5 s and
±10 s the speed changes also preserved all printed guesses with replayed
historical weather. These measurements exclude live service latency.

The desktop filename parser matched all 40 public start timestamps
exactly in the New York time zone, up from zero in v0.1.1. The CLI
benchmark always uses the CSV time directly, so this improvement to
file opening does not change its hit counts.

For an individual recording, I ran each of the 18 May 17 clips separately
through `phones -quick -slack 10 -all -only CASE`, alternating which
version went first. Each invocation started a new process, decoded the
audio and searched the cached public traffic. The weather responses
were replayed, with external requests disabled. This uses the tightest time
setting in v0.1.1 and includes process startup but excludes the GUI.

| Rough-first, ±10 s | Total for 18 launches | Median per recording |
|---|---:|---:|
| v0.1.0 (same code as 4d636cd) | 52.51 s | 2.77 s |
| 563c401 | 7.16 s | 0.37 s |

The **7.34×** speedup applies to cached traffic. With an empty traffic
cache and the same replayed weather, R01 at ±10 s took 10.27 s on
v0.1.0 and 7.22 s on 563c401. Immediate repeats took 2.48 s and
0.37 s respectively. One network run per version gives no reliable
speed ratio for first downloads.

The latest changes skip already scored coordinates during a climb,
reuse flight scores until a detection changes the spectrum, and
search short noise windows eight levels at a time on AVX machines.
Against dfe9195, all printed guesses agreed after removing elapsed times
on the 18 clips at both clock settings and all four shifts above, on the
other 22 clips at ±5 s, and with full tracks on May 17 at ±5 s.

Accuracy changed between releases. On the 17 comparable clips at ±10 s,
first hits within 100, 500 and 1,000 m went from 5, 14 and 14 to 8, 13
and 13. Hits anywhere in the list went from 6, 15 and 15 to 10, 16 and
16. On R35 the 190 m location ranked second behind one 1,151 m away
for the same aircraft. At ±5 s all six counts improved.

With the public archive cached, the 18-clip rough-first command went
from 9.53 s at 0749a12 to **6.81 s** at c3c2a67 (1.40×, 29% less elapsed
time). Three alternating runs took 9.54, 9.30 and 9.53 s before and
6.69, 6.81 and 7.00 s after. The printed guesses at the published times
were identical. Regional lookups now keep a filtered half hour alongside
the original compressed file. The cache checks the bounds and both file
checksums before use. It keeps up to 96 extra files, each smaller than
its source. The desktop also analyzes clips up to five minutes long
while waiting for weather and traffic. The CLI timings exclude that UI
optimization.

For a separate network check, a single R01 CLI run with an empty traffic
cache took 11.08 s before overlapping folder discovery with traffic
retrieval and 8.01 s after. Two repeats after that took 0.37 and 0.38 s.
All used cached public terrain and replayed weather. The cold runs each
downloaded public traffic and can vary with network conditions. They
do not establish a repeatable speed ratio or include app startup.

The 18-clip rough-first command took a median **9.53 s** at 0749a12,
down from **13.22 s** at 32ccff4 (28% less elapsed time). Three alternating
runs took 10.03, 9.53 and 9.43 s versus 13.36, 13.22 and 12.82 s. All
three new runs returned identical guesses. These timings use cached
public half-hour files and shortlisted tracks. Download times can vary.

The 18-clip full-track command (including R60) took 30.21 s at
4d636cd and a median **5.79 s** at 32ccff4, a **5.2×** speedup. The
three runs took 5.79, 5.72 and 6.05 s with seven workers. With local
alternatives but before sharing spectral folding, the median at 7452f62
was 5.91 s (5.91, 5.93, 5.61). The difference is small relative to the
run-to-run variation. The earlier 501bead without the new alternatives
took a median 5.68 s with seven workers, and 7.22 and 7.37 s with the
old four-worker limit. Both worker counts gave the same guesses there.
The default leaves one logical CPU
free and caps workers at eight. Set `GEOGUESSER_WORKERS=4` to lower it.

The cached batch measurements are elapsed CLI times on a Core Ultra 7 256V, Linux amd64, Go 1.27.5,
with the same cached archive and replayed historical weather responses,
excluding builds and downloads. There is no same-machine speed comparison
with Dopplergeist. The staged search can overlook an isolated peak.
With longer recordings or a deferred lookup, the solver keeps weak candidates
for refinement because the initial score can be misleading.

#### Alternative locations and aircraft identification

In a regional search, two strong single-aircraft matches can be close in
score because one fits a brief loud stretch. The solver also checks whether
a propeller hum follows the aircraft throughout the clip, allowing the
engine pitch to drift gradually. This check needs a complete track and
a short recording (up to five minutes). It can break a tie between
aircraft. It cannot recover a flight missing from the archive.

A high aircraft can sound much the same from either side of its path and
directly underneath. When two nearby places fit the same flight at the same
time, the solver checks the middle against the audio and surrounding flights.
It keeps at most five places as before. The app shows alternatives that score
above 85% of the first place.

Aircraft identification uses the first match’s
hexadecimal address against the [published addresses](https://github.com/1337isnot1337/DOPPLERGEIST/blob/HEAD/benchmarks/livermore-aircraft.csv).
The call sign alone can be misleading, as PXT795 is N795MM.

#### Historical weather

[Dopplergeist’s published benchmark](https://github.com/1337isnot1337/DOPPLERGEIST/blob/HEAD/benchmarks/LIVERMORE.md)
uses 17 recordings from 17 May 2026. It leaves out N7PG_R60. Both searches get
the published start time ±5 seconds, the box 37.55–37.85° N, 122.00–121.60° W
and the day’s ADSB.lol traffic. Each program selects aircraft from the archive
itself. These counts use only the first place, even when the program is unsure.
An unanswered case counts as a miss.

| First place | 100 m | 500 m | 1 km | Of |
|---|---|---|---|---|
| Geoguesser bd74af1, full tracks | 6 | 11 | 11 | 17 |
| Geoguesser 2a420f3, full tracks | 7 | 12 | 12 | 17 |
| Geoguesser d8ceb1c, full tracks | 8 | 14 | 14 | 17 |
| Geoguesser 651b25d, full tracks | 8 | 15 | 15 | 17 |
| Dopplergeist e61260e, published | 3 | 9 | 12 | 17 |
| Geoguesser 2a420f3, rough tracks first | 4 | 11 | 12 | 17 |
| Geoguesser d8ceb1c, rough tracks first | 6 | 13 | 13 | 17 |
| Geoguesser 651b25d, rough tracks first | 6 | 14 | 14 | 17 |
| Five other days at 2a420f3, rough tracks first | 5 | 12 | 13 | 22 |
| Five other days at d8ceb1c and 651b25d, rough tracks first | 4 | 11 | 13 | 22 |

With full tracks, the new check moved R38 from 6,644 m off to 168 m.
It was already among the alternatives, so this improved the first place
without changing how many recordings had a nearby place in the list.
At 651b25d, R36 put the right aircraft outside the top five. For R57 the
old time window supplied only three points for the aircraft, all after the clip.

| 17 cases | Right aircraft first | Any within 100 m | Any within 500 m | Any within 1 km |
|---|---|---|---|---|
| Full tracks, d8ceb1c | 14 | 8 | 15 | 15 |
| Full tracks, 651b25d | 15 | 8 | 15 | 15 |
| Rough tracks first, d8ceb1c | 13 | 7 | 15 | 15 |
| Rough tracks first, 651b25d | 14 | 7 | 15 | 15 |
| Dopplergeist e61260e, published | 14 | 14 | 15 | 16 |

The phone command counts the best five places, including guesses. On
the other 22 recordings with rough tracks first, both versions identified
13 aircraft first and placed 18 of the 22 within 1 km in the top five.
Dopplergeist lists more alternatives on some recordings and gave no
place on one. The two programs use different rules for confidence.

#### Clock uncertainty and speed

For strong single-flight matches with more than one and at most ten
seconds of slack, f3ef810 also tests two places along the track. It moves
the clock by two thirds of the allowed error each way and checks the audio
against nearby flights again. The stated time keeps first place. Existing
close rivals keep their slots, so some weaker guesses can drop out of the
five. These alternatives represent possible clock errors on the same pass.
They are correlated and should not be counted as independent detections.

With historical weather, full tracks and stated times three seconds early,
the extra guesses raised the number with a listed place within 100 m from
1 to 4 of 17. Three seconds late, it rose from 0 to 2. The corresponding counts
within 1 km stayed at 14 and 15. At the published times, the first-place,
aircraft and top-five counts above stayed the same for both searches and
for the other 22 rough-first cases.

The full-track phone command took 30.21 s at 4d636cd and 11.50 s at
73ecc36 (2.6× faster). This timed all 18 May 17 clips including R60, with
the same cached traffic and historical weather responses, four workers,
Go 1.27.5 and a Core Ultra 7 256V on Linux. Builds and downloads were
excluded. A separate CPU-profiled pair took 30.25 and 11.44 s. These are
local measurements. Other hardware, especially CPUs without AVX, may
see different gains. We have no same-machine timing for Dopplergeist.

The solver shares one analysis across search passes, reuses resampling
filters and skips previously visited grid cells in groups of 64. On amd64
with AVX it accumulates eight pitches at once. Other CPUs use the scalar
implementation. That version still used a uniform grid. The later staged search keeps
the same final pitch resolution.

#### Seasonal air

To check what happens when weather data is unavailable, we repeated the
same comparison with `-weather=false`. Here the midpoint check recovered
two places within 500 m. With full tracks, R13 went from 1,054 m to 480 m
for the closest listed place and R17 from 1,305 m to 176 m.

| 17 cases with seasonal air | Right aircraft first | First within 1 km | Any within 100 m | Any within 500 m | Any within 1 km |
|---|---|---|---|---|---|
| Full tracks, d8ceb1c | 12 | 10 | 8 | 13 | 13 |
| Full tracks, 651b25d | 13 | 11 | 8 | 15 | 15 |
| Rough tracks first, d8ceb1c | 13 | 10 | 5 | 12 | 13 |
| Rough tracks first, 651b25d | 14 | 11 | 6 | 14 | 15 |

With the stated time shifted three seconds either way, the number within
500 m anywhere in the list rose by one in each full-track run. First-place
counts at 1 km were unchanged in those runs. On the other 22 recordings
with rough tracks first, both versions identified 13 aircraft first and
placed 14 first guesses and 18 top-five guesses within 1 km.

#### Earlier changes and limits

The first change reduced the bonus for a second aircraft barely above the
detection threshold. The next gave more weight to the sound near closest
approach, where the pitch often changes fastest, and refined single-aircraft
locations down to the same 10 m step used for multiple aircraft. With full
tracks, R18 went from 10,274 m off to 175 m and R35 from 8,722 m to 200 m.
Both were close calls. With rough tracks first, R18 still went to the wrong
aircraft, with a place 55 m away in third.

**Checks beyond the comparison.** Across all 40 recordings with rough tracks
first, the change from 2a420f3 gained one first place at each distance
(10, 24 and 26 at d8ceb1c). On the five other days one mirrored flight switched
to the correct side and another to the wrong side. With the May 17 start
times stated three seconds early (`-late -3`), full tracks put 10 of 17
within 1 km both times. Three seconds late (`-late 3`), the count fell
from 12 to 11. A single straight flight can fit at several clock offsets
by moving the listener along the flight path.

The same two of six simulated New York rounds landed within 1 km before and after
(`bench -day 2026-09-08 -length 90s -slack 5 -seed 392 -n 2`). These are
small samples. The phone cases were used during development and cannot
establish how often the change will help on new recordings.

To repeat the comparison, use the dataset folder described below and omit
N7PG_R60 when counting the May 17 results. Use a separate data folder for
the rough search because a cached full day takes precedence over `-quick`.

```sh
GEOGUESSER_DATA="$PWD/phones-full" go run . phones -data "$DIR" -slack 5 -all
for day in 09 12 13 14 16 17; do
  GEOGUESSER_DATA="$PWD/phones-quick" go run . phones -data "$DIR" -slack 5 -quick -day "2026-05-$day"
done
```

#### Earlier runs with other timing settings

| Within | 100 m | 500 m | 1 km | Of |
|---|---|---|---|---|
| 17 May, start time as published | 6 | 11 | 11 | 18 |
| 17 May, start time open by 2 minutes | 6 | 11 | 11 | 18 |
| 17 May, start time stated 3 s late, full tracks | 0 | 10 | 12 | 18 |
| 17 May, start time stated 3 s early, full tracks | 0 | 9 | 10 | 18 |
| The five other days, start time as published | 6 | 12 | 13 | 22 |
| The same, any place that the app shows | | | 19 | 22 |

### Ruling aircraft out first

The earlier runs used rough positions first and full tracks of some 30 aircraft
after, except where marked full tracks and for the two Texas runs with only
the day known. Against full tracks of everything,
that changes little: the harbor went from 37 to 13 m, the Texas ones from 68 to 72
and from 123 to 101, and as many phones were placed. The rough positions are off by
half a second and 10 m of height for the most part. What gets lost are the faintest:
of the harbor hour's parts below, which were found with full tracks, the first and
the third alone are no longer placed.

### Parts of the harbor hour

With the time given to the second:

| Part | Best answer | Runner-up |
|---|---|---|
| The whole hour | 37 m off, score 118 | 1.5 km off, score 69 |
| Both propeller flyovers, 18 minutes | 73 m off, score 84 | 5.4 km off, score 56 |
| Third alone (King Air) | 116 m off, score 23.9 | 46 km off, score 23.7 |
| Second alone (PC-12) | 5.4 km off, score 51.5: the mirrored side | 62 m off, score 51.3 |
| First alone (a CRJ-900 jet, 90 seconds) | 256 m off, score 12 | 64 km off, score 9 |

The jet was turning as it passed, so it has no mirrored side. It cannot be heard
by ear.

The recordings are not in the repository. `real` wants them in `-data DIR` as
`colsto/clip.wav`, `172/clip.wav` and `435/clip.wav`, and `phones` wants the
dataset's table and, in `wav`, its recordings. The flights are downloaded.

## Data

Flights from [adsb.fi](https://adsb.fi), for personal, non-commercial use. Map
© [OpenStreetMap](https://www.openstreetmap.org/copyright) contributors.
Weather from [Open-Meteo](https://open-meteo.com) (CC BY 4.0). Elevation from [Terrain Tiles](https://registry.opendata.aws/terrain-tiles/).
Aircraft types from [Mictronics](https://github.com/Mictronics/readsb-protobuf).
