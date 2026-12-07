`tone.ogg` is a one-second 440 Hz mono tone, generated with:

```
ffmpeg -f lavfi -i "sine=frequency=440:sample_rate=16000:duration=1" -ac 1 \
  -c:a libopus -b:a 16k -application voip -frame_duration 20 \
  -map_metadata -1 -fflags +bitexact -flags:a +bitexact tone.ogg
```
