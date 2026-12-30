"""Add Waddle's rock-paper-scissors and tic-tac-toe Actions to the current rig at 20 fps."""
import bpy
from math import sin, tau

scene = bpy.context.scene
rig = next(obj for obj in scene.objects if obj.type == 'ARMATURE')
actions = bpy.data.actions
lengths = {'RPS Invite': 26, 'RPS Wait': 40, 'RPS Throw': 46, 'RPS Win': 52, 'RPS Lose': 56}
lengths.update({'TTT Invite': 30, 'TTT Wait': 48, 'TTT Move': 24, 'TTT Win': 52, 'TTT Lose': 56})


def pose(name, t):
    # Ease between beats. The wing opens out from the shoulder before lifting.
    def ease(a, b):
        x = min(1, max(0, (t - a) / (b - a)))
        return x*x*(3-2*x)

    def beat(a, b, c):
        return ease(a, b) - ease(b, c)

    turn = 1
    lift = .85
    other = hop = bow = nod = blink = fan = jaw = happy = sleepy = determined = 0
    # Wing.L is on camera right. Keep the opposite wing tucked until the result.
    throw_angle = -.67
    tilt = .16
    if name == 'TTT Invite':
        # Turn to the player and point twice at the board below.
        turn = ease(3, 15)
        hop = .16*beat(3, 9, 15)
        bow = -.12*beat(0, 3, 7) - .09*turn
        point = beat(12, 16, 20) + beat(20, 24, 28)
        lift = .96*beat(5, 11, 16) - .49*turn - .55*point
        nod = -.13*turn - .18*point
        tilt = -.12*turn
        blink = beat(2, 4, 6)
        jaw = .26*beat(20, 24, 28)
    elif name == 'TTT Wait':
        a = tau*t/48
        glance = beat(11, 22, 34)
        tilt = -.12 + .14*sin(a)
        nod = -.13 + .34*glance
        bow = -.09 + .026*sin(2*a)
        lift = -.49 + .09*sin(a) - .27*beat(36, 40, 44)
        blink = beat(12, 14, 16)
    elif name == 'TTT Move':
        # Study the grid, wind up, stamp the O at index 14, then recoil.
        think = beat(0, 5, 10)
        tap = beat(10, 14, 21)
        tilt = -.12 + .45*think
        lift = -.49 + 1.52*beat(2, 10, 14) - .74*tap
        bow = -.09 + .12*think - .22*tap
        nod = -.13 - .17*tap
        determined = ease(0, 4)-ease(14, 19)
        jaw = .25*beat(12, 14, 18)
    elif name in ('TTT Win', 'TTT Lose'):
        end = lengths[name]-1
        turn = 1-ease(end-12, end-1)
        hop = .14*beat(end-12, end-7, end-1)
        hold = ease(0, 9)*turn
        tilt = -.12*turn
        lift = -.49*(1-ease(0, 9))
        bow = -.09*(1-ease(0, 9))
        nod = -.13*(1-ease(0, 9))
        if name == 'TTT Win':
            # A victory jump followed by a proud slow nod.
            u = (t-6)/13
            if 0 < u < 1:
                hop = .43*4*u*(1-u)
            salute = 1.38*hold - .53*beat(19, 29, 39)
            lift += salute
            other = salute
            bow -= .18*beat(1, 5, 8) + .12*beat(17, 20, 24)
            nod += .24*hold - .47*beat(22, 29, 35)
            happy = ease(4, 8)-ease(33, 39)
            jaw = .44*beat(6, 12, 20)
            fan = .21*beat(2, 13, 34)
        else:
            # Double take, then shake the head over the lost game.
            slump = ease(7, 15)-ease(37, 49)
            tilt += .40*beat(0, 5, 11)
            bow -= .31*slump
            nod += .24*beat(0, 5, 11)-.35*slump
            lift -= .86*hold
            other = -.86*hold
            jaw = .39*beat(0, 6, 13)
            sleepy = ease(9, 15)-ease(36, 45)
            blink = beat(4, 6, 8)
    elif name == 'RPS Invite':
        turn = ease(3, 16)
        hop = .19 * beat(4, 9, 15)
        bow = -.18*beat(0, 4, 8) - .09*beat(12, 15, 19)
        lift = .85*ease(9, 20) + .55*beat(12, 17, 22)
        tilt *= ease(15, 25)
        blink = beat(2, 4, 6)
        jaw = .38*beat(14, 17, 21)
        other = .42*beat(4, 9, 15)
    elif name == 'RPS Wait':
        a = tau*t/40
        tilt += .11*sin(a)
        lift += .065*sin(a) + .31*beat(16, 20, 24) + .24*beat(24, 27, 31)
        bow = .028*sin(a)
        nod = .1*beat(17, 21, 28)
        blink = beat(31, 33, 35)
    elif name == 'RPS Throw':
        # Three pumps, then hold the reveal from frame index 24.
        tilt *= 1-ease(0, 5)
        pump = sum(beat(i, i+4, i+8) for i in (0, 8, 16))
        strike = ease(20, 24)
        lift = .85 + 1.01*pump + (throw_angle - .85)*strike
        bow = .08*pump - .14*strike
        nod = .15*pump - .13*beat(21, 24, 30)
        determined = ease(0, 4)-ease(24, 29)
        jaw = .38*beat(21, 25, 30)
    else:
        win = name == 'RPS Win'
        end = lengths[name]-1
        turn = 1-ease(end-12, end-1)
        hop = .14*beat(end-12, end-7, end-1)
        tilt = 0
        lift = throw_angle*(1-ease(0, 10))
        bow = -.14*(1-ease(0, 6))
        if win:
            # Hold a single victory pose across both jumps.
            other = 1.4*(ease(1, 10)-ease(33, 43))
            lift += other
            for start in (4, 19):
                u = (t-start-3)/10
                if 0 < u < 1:
                    hop = .37*4*u*(1-u)
                bow -= .18*beat(start-3, start+2, start+5)
                jaw += .48*beat(start, start+7, start+14)
            fan = .24*beat(2, 13, 37)
            happy = ease(2, 5)-ease(32, 37)
            nod = .21*beat(3, 12, 35)
            tilt = -.23*beat(27, 34, 42)
        else:
            slump = ease(6, 17)-ease(36, 49)
            bow -= .39*slump
            nod = .21*beat(0, 5, 10)-.46*slump
            tilt = .24*slump
            fan = -.20*slump
            lift = (throw_angle - .06*ease(0, 12))*turn
            other = -.73*ease(0, 8)*turn
            jaw = .32*beat(0, 5, 15)
            sleepy = ease(7, 13)-ease(37, 45)
            blink = beat(3, 5, 7)
    values = {}
    def bone(key, rotation=(0, 0, 0), location=(0, 0, 0)):
        values[f'pose.bones["{key}"].rotation_euler'] = rotation
        values[f'pose.bones["{key}"].location'] = location

    bone('Root', (0, 0, 1.17*turn), (0, 0, hop))
    bone('Chest', (0, bow, 0))
    shake = .41*sin(tau*(t-13)/13)*slump if name == 'TTT Lose' else 0
    bone('Head', (tilt, nod, .045*turn + shake))
    bone('Crest', (0, -.55*nod + .32*lift, 0))
    bone('Jaw', (0, -jaw, 0))
    bone('Fan', (0, .37*turn-fan, 0))
    values['pose.bones["Fan"].scale'] = (1-.45*turn, 1, 1-.48*turn)
    for side, sign, height in [('L', -1, lift), ('R', 1, other)]:
        if side == 'L':
            spread = min(1, turn + abs(height)*2) if name == "RPS Invite" else turn
        elif name in ('RPS Win', 'RPS Lose', 'TTT Win', 'TTT Lose'):
            spread = ease(0, 8)*turn
        else:
            spread = min(1, abs(height)*2)
        bone('Wing.'+side, (0, -height, sign*1.28*spread), (0, sign*.16*spread, 0))
        bone('Leg.'+side, (0, sign*.65*hop, 0))
        for key, value in [('Blink', blink), ('Happy', happy), ('Sleepy', sleepy), ('Determined', determined)]:
            values[f'["{key}.{side}"]'] = (value,)
    return values


for name, frames in lengths.items():
    if name in actions:
        continue
    action = actions['Idle'].copy()
    action.name = name
    action.use_fake_user = True
    action.frame_start, action.frame_end = 1, frames
    curves = action.layers[0].strips[0].channelbags[0].fcurves
    samples = [pose(name, i) for i in range(frames)]
    for path in samples[0]:
        if path.startswith('["') and not curves.find(path):
            curves.new(path)
    for curve in curves:
        path = curve.data_path
        default = 1 if path.endswith('.scale') else 0
        values = [p[path][curve.array_index] if path in p else default for p in samples]
        keys = curve.keyframe_points
        keys.clear()
        for i in ([0, frames-1] if min(values) == max(values) else range(frames)):
            keys.insert(i+1, values[i], options={'FAST'}).interpolation = 'LINEAR'
        curve.update()
