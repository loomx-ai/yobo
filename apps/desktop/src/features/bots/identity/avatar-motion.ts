export type AvatarActivity = "idle" | "thinking" | "working" | "reading" | "waiting" | "replying";

const gestures = {
  thinking: ["ponder", "glance", "tilt", "blink"],
  working: ["peek", "scan", "nod"],
  reading: ["scan", "inspect", "trace"],
  replying: ["nod", "glance", "peek"],
} as const;

type Gesture = (typeof gestures)[keyof typeof gestures][number];
type Moving = keyof typeof gestures;
type Pose = { x: number; y: number; nextX?: number; nextY?: number; body?: "tilt" | "lean" | "nod"; blink?: boolean };

const poses: Record<Gesture, Pose> = {
  blink: { x: 0, y: 0, blink: true },
  glance: { x: 4.4, y: -0.8 },
  ponder: { x: 3.8, y: -3.5, nextX: 0.8 },
  tilt: { x: 3.2, y: -2.8, body: "tilt" },
  peek: { x: 4.5, y: 1.2, body: "lean", blink: true },
  scan: { x: -4.5, y: -1.2, nextX: 4.5, nextY: 1.2 },
  inspect: { x: 3.8, y: 2.8, nextX: 2, nextY: -0.8, body: "lean" },
  trace: { x: 2.8, y: -3, nextX: -3.8, nextY: 2.6, blink: true },
  nod: { x: 0, y: 2.6, nextY: -0.6, body: "nod" },
};

function frames(steps: [number, string][]): Keyframe[] {
  return steps.map(([offset, transform]) => ({ offset, transform, easing: "ease-in-out" }));
}

function nextGesture(activity: Moving, previous?: Gesture) {
  const choices = gestures[activity].filter((name) => name !== previous);
  const name = choices[Math.floor(Math.random() * choices.length)];
  const pose = poses[name];
  const side = Math.random() < 0.5 ? -1 : 1;
  const look = (x: number, y: number) => `translate(${side * x}px, ${y}px)`;
  const first = look(pose.x, pose.y);
  const second = look(pose.nextX ?? pose.x, pose.nextY ?? pose.y);
  let body: Keyframe[] | undefined;
  if (pose.body === "tilt") {
    const tilt = `rotate(${side * 7}deg)`;
    body = frames([[0, "none"], [.13, "none"], [.29, tilt], [.6, tilt], [.76, `rotate(${side * -1.4}deg)`], [1, "none"]]);
  } else if (pose.body === "lean") {
    const lean = `${look(1.2, -0.9)} rotate(${side * 5}deg)`;
    body = frames([[0, "none"], [.12, "none"], [.28, lean], [.58, lean], [.73, `translateY(.5px) rotate(${side * -2}deg)`], [.83, "none"], [1, "none"]]);
  } else if (pose.body === "nod") {
    body = frames([[0, "none"], [.12, "none"], [.27, "scale(1.025,.94)"], [.39, "scale(1.025,.94)"], [.53, "scale(.99,1.03)"], [.78, "none"], [1, "none"]]);
  }
  return {
    name, body,
    gaze: frames([[0, "none"], [.08, "none"], [.16, first], [.34, first], [.48, second], [.67, second], [.8, "none"], [1, "none"]]),
    eyes: pose.blink && frames([[0, "none"], [.47, "scaleY(1)"], [.505, "scaleY(.12)"], [.54, "scaleY(1)"], [1, "none"]]),
    duration: 2000 + Math.floor(Math.random() * 900),
  };
}

type Beat = ReturnType<typeof nextGesture>;
type Play = (beat: Beat, start: number) => void;

function motionTrack(activity: Moving) {
  const players = new Set<Play>();
  let beat = nextGesture(activity);
  const now = () => Number(document.timeline.currentTime ?? performance.now());
  let start = now();
  const advance = () => {
    beat = nextGesture(activity, beat.name);
    start = now();
    for (const play of players) play(beat, start);
    timer = window.setTimeout(advance, beat.duration);
  };
  let timer = window.setTimeout(advance, beat.duration);
  return {
    join(play: Play) {
      players.add(play);
      play(beat, start);
    },
    leave(play: Play) {
      players.delete(play);
      if (players.size) return false;
      clearTimeout(timer);
      return true;
    },
  };
}

const tracks = new Map<string, ReturnType<typeof motionTrack>>();

export function followAvatarMotion(figure: SVGGElement, botId: string, activity?: AvatarActivity) {
  if (!activity || activity === "idle" || activity === "waiting") return;
  const key = JSON.stringify([botId, activity]);
  const gaze = figure.querySelector<SVGGElement>(".avatar-gaze")!;
  const eyes = figure.querySelector<SVGGElement>(".avatar-eyes")!;
  const preference = matchMedia("(prefers-reduced-motion: no-preference)");
  let animations: Animation[] = [];
  const clear = () => {
    for (const animation of animations) animation.cancel();
    animations = [];
    delete figure.dataset.gesture;
  };
  const play: Play = (beat, start) => {
    clear();
    figure.dataset.gesture = beat.name;
    animations.push(gaze.animate(beat.gaze, beat.duration));
    if (beat.body) animations.push(figure.animate(beat.body, beat.duration));
    if (beat.eyes) animations.push(eyes.animate(beat.eyes, beat.duration));
    for (const animation of animations) animation.startTime = start;
  };
  const leave = () => {
    if (tracks.get(key)?.leave(play)) tracks.delete(key);
    clear();
  };
  const sync = () => {
    if (!preference.matches) return leave();
    const track = tracks.get(key) ?? motionTrack(activity);
    tracks.set(key, track);
    track.join(play);
  };
  sync();
  preference.addEventListener("change", sync);
  return () => {
    preference.removeEventListener("change", sync);
    leave();
  };
}
