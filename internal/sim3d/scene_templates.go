package sim3d

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/liostech/lioside/internal/sim"
)

var (
	reDisallowedGlobals = regexp.MustCompile(`\b(?:fetch|XMLHttpRequest|WebSocket|EventSource|importScripts|document|window|localStorage|sessionStorage|indexedDB|eval|Function|globalThis)\b`)
	reRadialWithSize    = regexp.MustCompile(`(?s)<(Cylinder|Cone|Sphere|Capsule)\b[^>]*\bsize\s*=`)
)

// ValidateSceneTSX statically checks declarative lioslab/3d TSX scene code before saving/hot-reloading.
func ValidateSceneTSX(code string) (ok bool, warnings []string, errMsg string) {
	src := strings.TrimSpace(code)
	if len(src) < 20 {
		return false, nil, "scene.tsx is too short; export a default component returning <Arena>...</Arena>."
	}
	if len(src) > 128*1024 {
		return false, nil, "scene.tsx exceeds 128 KB limit."
	}
	if reDisallowedGlobals.MatchString(src) {
		return false, nil, "scene.tsx must not reference browser/network globals (fetch, window, document, eval, etc.)."
	}
	if !strings.Contains(src, "lioslab/3d") {
		warnings = append(warnings, `Missing import from "lioslab/3d" (e.g. import { Arena, Box, Rover } from "lioslab/3d";).`)
	}
	if !strings.Contains(src, "<Arena") {
		warnings = append(warnings, "Scene should use <Arena ...> as the root 3D container (not <World>).")
	}
	if !strings.Contains(src, "export default") {
		return false, warnings, "scene.tsx must have an `export default function Scene()` component."
	}
	if m := reRadialWithSize.FindStringSubmatch(src); len(m) == 2 {
		warnings = append(warnings, fmt.Sprintf("<%s> uses `radius` (and `height`/`length`), NOT `size={[w,h,d]}` — update props to radius/height so geometry renders accurately.", m[1]))
	}
	return true, warnings, ""
}

// Scene3DAPIGuide returns an authoritative, compact reference for AI agents generating lioslab/3d scene.tsx files,
// grounded in the active 2D circuit's exact part IDs.
func Scene3DAPIGuide(boardID string, parts []sim.PartDTO) string {
	var sb strings.Builder
	sb.WriteString("# Lioslab 3D Scene API (`lioslab/3d`)\n")
	sb.WriteString("Coordinate system: centimeters (cm), Y-up (y=0 floor), +X forward, rotations in degrees.\n")
	sb.WriteString("ALWAYS import from `\"lioslab/3d\"` and `export default function Scene()` returning `<Arena ...>...</Arena>`.\n\n")
	sb.WriteString("Valid Components (use exact prop names!):\n")
	sb.WriteString("- Environment: <Arena floor=\"grid|mat|wood|sumo\" size={[w,d]} walls wallHeight={14} gravity={-980} camera=\"orbit|chase|top|fpv\" />, <Track preset=\"circuit|oval|figure8|slalom|custom\" lineWidth={3.8} />, <Conveyor pos size={[w,h,d]} speed dir bind=\"motor1\" />, <Group pos rot scale>, <Light kind pos color intensity />\n")
	sb.WriteString("- Geometry (common props: id, pos={[x,y,z]}, rot={[rx,ry,rz]}, color, physics=\"static|dynamic|kinematic|zone|none\", pickup):\n")
	sb.WriteString("  * <Box size={[w,h,d]} /> and <RoundedBox size={[w,h,d]} radius={1.5} />\n")
	sb.WriteString("  * <Cylinder radius={r} height={h} /> (or radiusTop/radiusBottom) — DO NOT pass `size`\n")
	sb.WriteString("  * <Cone radius={r} height={h} /> — DO NOT pass `size`\n")
	sb.WriteString("  * <Sphere radius={r} /> and <Capsule radius={r} length={l} /> — DO NOT pass `size`\n")
	sb.WriteString("  * <Torus radius={r} tube={t} />, <Plane size={[w,h]} />, <Extrude>, <Mesh>, <Model src fit ground />\n")
	sb.WriteString("- Hardware (bind to 2D part IDs): <Rover id pos={[x,z]} yaw left=\"motor1\" right=\"motor2\" drive=\"diff|mecanum\" />, <SG90 bind=\"servo1\" pos axis=\"x|y|z\" min={0} max={180} />, <MotorJoint bind pos axis />, <Gripper bind pos radius />, <HCSR04 bind=\"hc1\" pos rot beam />, <VL53L0X bind pos rot beam />, <IRSensor bind pos rot />, <OLED bind pos rot size={[w,h]} />, <LCD bind pos rot />, <LED bind pos color />, <RGBLed bind pos />, <Camera id bind=\"cam-ov2640\" pos rot fov={70} width={160} height={120} fps={10} preview />\n")
	sb.WriteString("- Hooks & HUD: useHardware() methods: hw.servo(id)->{deg,rad,norm}, hw.motor(id)->tps, hw.stepper(id)->{angle,steps}, hw.led(id)->0..1, hw.rgb(id)->[r,g,b], hw.pixel(id,i), hw.audio(id)->{active,rms,hz}, hw.signal(id,key), hw.text(id,key), hw.setSensor(id,key,val) (DO NOT access hw.servos or hw.leds); useFrame(({ dt, time, hw, getRover, setPos, setRot, setColor, setScale, every }) => ...); useState(); <Panel id title pos=\"top-right\">, <Stat label value>, <Button>, <Slider>, <Toggle>, <Select>, <DrawTool>, <CameraPreview />\n\n")
	sb.WriteString(fmt.Sprintf("Active Board: %s\n", boardID))
	if len(parts) == 0 {
		sb.WriteString("Active 2D Bench Parts: (none placed yet — add parts via sim_apply_circuit or sim_control)\n")
	} else {
		sb.WriteString("Active 2D Bench Parts (use these exact IDs for `bind` / `left` / `right`):\n")
		for _, p := range parts {
			sb.WriteString(fmt.Sprintf("- id=%q type=%q\n", p.ID, p.Type))
		}
	}
	return sb.String()
}

// GenerateSceneTemplate creates a ready-to-run lioslab/3d scene.tsx bound to existing 2D bench parts when available.
func GenerateSceneTemplate(name string, parts []sim.PartDTO) string {
	findID := func(types ...string) string {
		for _, want := range types {
			for _, p := range parts {
				if strings.EqualFold(p.Type, want) {
					return p.ID
				}
			}
		}
		return ""
	}
	findNth := func(partType string, idx int) string {
		n := 0
		for _, p := range parts {
			if strings.EqualFold(p.Type, partType) {
				if n == idx {
					return p.ID
				}
				n++
			}
		}
		return ""
	}

	leftMotor := findNth("motor", 0)
	if leftMotor == "" {
		leftMotor = "motor1"
	}
	rightMotor := findNth("motor", 1)
	if rightMotor == "" {
		rightMotor = "motor2"
	}
	sonar := findID("hc-sr04")
	if sonar == "" {
		sonar = "hc1"
	}
	servo1 := findNth("servo", 0)
	if servo1 == "" {
		servo1 = "servo1"
	}
	servo2 := findNth("servo", 1)
	if servo2 == "" {
		servo2 = "servo2"
	}
	led1 := findID("led")

	switch strings.ToLower(strings.TrimSpace(name)) {
	case "line-follower", "line", "track":
		irL := findNth("obstacle", 0)
		if irL == "" {
			irL = "ir1"
		}
		irR := findNth("obstacle", 1)
		if irR == "" {
			irR = "ir2"
		}
		return fmt.Sprintf(`import { Arena, Track, Rover, IRSensor, TTWheel } from "lioslab/3d";

export default function LineFollowerScene() {
  return (
    <Arena floor="mat" size={[240, 180]} walls={false} camera="orbit">
      <Track preset="circuit" lineWidth={3.8} />
      <Rover id="rover" pos={[-60, 0]} yaw={0} left="%s" right="%s" drive="diff">
        <TTWheel bind="%s" pos={[0, 3.2, -7.5]} side="left" />
        <TTWheel bind="%s" pos={[0, 3.2, 7.5]} side="right" />
        <IRSensor bind="%s" pos={[9, 1.5, -2.6]} rot={[0, 0, -90]} />
        <IRSensor bind="%s" pos={[9, 1.5, 2.6]} rot={[0, 0, -90]} />
      </Rover>
    </Arena>
  );
}
`, leftMotor, rightMotor, leftMotor, rightMotor, irL, irR)

	case "robot-arm", "arm", "servo":
		return fmt.Sprintf(`import { Arena, Box, Cylinder, SG90, Gripper } from "lioslab/3d";

export default function RobotArmScene() {
  return (
    <Arena floor="wood" size={[160, 120]} walls={false} camera="orbit">
      <Cylinder id="base" pos={[0, 4, 0]} radius={10} height={8} color="#334155" physics="static" />
      <SG90 bind="%s" pos={[0, 8, 0]} axis="y" min={0} max={180}>
        <Box pos={[0, 9, 0]} size={[4, 18, 4]} color="#38bdf8" physics="kinematic" />
        <SG90 bind="%s" pos={[0, 18, 0]} axis="z" min={0} max={180}>
          <Box pos={[10, 0, 0]} size={[20, 3, 3]} color="#f59e0b" physics="kinematic" />
          <Gripper id="claw" bind="%s" pos={[21, 0, 0]} radius={5} />
        </SG90>
      </SG90>
      <Box id="cube1" pos={[24, 4, 10]} size={[6, 6, 6]} color="#10b981" physics="dynamic" pickup />
      <Box id="cube2" pos={[24, 4, -10]} size={[6, 6, 6]} color="#ef4444" physics="dynamic" pickup />
    </Arena>
  );
}
`, servo1, servo2, servo2)

	case "conveyor-cam", "conveyor", "camera":
		return fmt.Sprintf(`import { Arena, Conveyor, Box, Camera, SG90 } from "lioslab/3d";

export default function ConveyorVisionScene() {
  return (
    <Arena floor="grid" size={[200, 140]} walls camera="orbit">
      <Conveyor id="belt" pos={[0, 6, 0]} size={[120, 10, 26]} speed={24} dir={[1, 0]} bind="%s" />
      <Box id="pkg_red" pos={[-40, 15, 0]} size={[9, 8, 9]} color="#ef4444" physics="dynamic" />
      <Box id="pkg_blue" pos={[-16, 15, 0]} size={[9, 8, 9]} color="#38bdf8" physics="dynamic" />
      <SG90 bind="%s" pos={[20, 11, -15]} axis="y" min={0} max={180}>
        <Box pos={[0, 0, 8]} size={[3, 6, 16]} color="#f59e0b" physics="kinematic" />
      </SG90>
      <Camera id="esp_cam" bind="cam-ov2640" pos={[0, 34, 0]} rot={[0, 0, -90]} fov={60} width={160} height={120} fps={8} preview />
    </Arena>
  );
}
`, leftMotor, servo1)

	default: // "obstacle"
		ledLine := ""
		if led1 != "" {
			ledLine = fmt.Sprintf("\n        <LED bind=\"%s\" pos={[-4, 7.5, 0]} color=\"#22c55e\" />", led1)
		}
		return fmt.Sprintf(`import { Arena, Box, Cylinder, Rover, HCSR04, LED } from "lioslab/3d";

export default function ObstacleRoverScene() {
  return (
    <Arena floor="grid" size={[200, 150]} walls wallHeight={14} camera="orbit">
      <Rover id="rover" pos={[-55, 0]} yaw={0} left="%s" right="%s" drive="diff">
        <HCSR04 bind="%s" pos={[9.5, 5.5, 0]} beam />%s
      </Rover>
      <Box id="crate1" pos={[10, 10, 0]} size={[20, 20, 20]} color="#f97316" physics="static" />
      <Box id="wall1" pos={[-10, 8, -42]} size={[32, 16, 12]} color="#a855f7" physics="static" />
      <Cylinder id="pillar1" pos={[50, 12, -36]} radius={10} height={24} color="#3b82f6" physics="static" />
      <Cylinder id="pillar2" pos={[56, 10, 36]} radius={12} height={20} color="#10b981" physics="static" />
    </Arena>
  );
}
`, leftMotor, rightMotor, sonar, ledLine)
	}
}
