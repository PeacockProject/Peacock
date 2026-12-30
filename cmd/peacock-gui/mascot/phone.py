"""Build Waddle's phone prop and seven scrolling Actions in the open Blender rig."""
import bpy
from math import cos, sin, pi

scene = bpy.context.scene
rig = next(o for o in scene.objects if o.type == 'ARMATURE')
lengths = {'Phone Out': 26, 'Phone Swipe': 18, 'Phone Meh': 32,
           'Phone Laugh': 42, 'Phone Cringe': 40, 'Phone Depressed': 60, 'Phone Away': 22}
assert not set(lengths).intersection(bpy.data.actions.keys())
assert 'Phone' not in rig.data.bones

# The feed slides up inside the bezel, folding away as it reaches the top edge.
bpy.ops.object.select_all(action='DESELECT')
rig.select_set(True)
bpy.context.view_layer.objects.active = rig
bpy.ops.object.mode_set(mode='EDIT')
for name, parent in [('Phone', 'Chest'), ('Feed', 'Phone')]:
    b = rig.data.edit_bones.new(name)
    b.head, b.tail = (0, 0, 1.55), (0, .32, 1.55)
    b.parent = rig.data.edit_bones[parent]
bpy.ops.object.mode_set(mode='OBJECT')
for name in ('Phone', 'Feed'):
    rig.pose.bones[name].rotation_mode = 'XYZ'

verts, faces, paints, groups = [], [], [], {'Phone': [], 'Feed': []}
def panel(x, y, z, w, h, radius, color, depth=.012, group='Phone'):
    start = len(verts)
    for dy in [depth/2, -depth/2]:
        for i, (sx, sz) in enumerate([(1,1), (-1,1), (-1,-1), (1,-1)]):
            for j in range(6):
                a = (i + j/5)*pi/2
                verts.append((x+sx*(w/2-radius)+radius*cos(a), y+dy,
                              1.55+z+sz*(h/2-radius)+radius*sin(a)))
    groups[group].extend(range(start, len(verts)))
    front = list(range(start+24, start+48))
    faces.extend([front, list(reversed(range(start, start+24)))])
    for i in range(24):
        j = (i+1)%24
        faces.append([start+i, start+j, start+24+j, start+24+i])
    paints.extend([color]*26)

panel(0, 0, 0, .68, 1.28, .12, 0, .135)
panel(0, -.069, 0, .63, 1.23, .10, 1)
panel(0, -.081, 0, .54, 1.08, .07, 2)
panel(0, -.094, .48, .16, .046, .022, 1)
panel(0, -.094, -.482, .21, .026, .012, 3)
panel(0, -.103, .01, .47, .81, .04, 4, group='Feed')
panel(-.055, -.116, .11, .25, .25, .124, 5, group='Feed')
panel(.14, -.116, -.17, .09, .09, .044, 3, group='Feed')
panel(.14, -.116, -.29, .09, .09, .044, 3, group='Feed')
panel(-.07, -.116, -.27, .24, .041, .02, 3, group='Feed')
mesh = bpy.data.meshes.new('Pocket screen')
mesh.from_pydata(verts, [], faces)
prop = bpy.data.objects.new('Pocket screen', mesh)
scene.collection.objects.link(prop)
prop.parent = rig
prop.modifiers.new('Rig', 'ARMATURE').object = rig
for key, ids in groups.items():
    prop.vertex_groups.new(name=key).add(ids, 1, 'REPLACE')
for color in ['48D9C2', '22344C', '112335', 'FFF7DD', '247B99', 'FFAD43']:
    mat = bpy.data.materials.new('Phone '+color)
    mat.diffuse_color = tuple((int(color[i:i+2],16)/255)**2.2 for i in (0,2,4))+(1,)
    mat.use_nodes = True
    tree = mat.node_tree
    emission = tree.nodes.new('ShaderNodeEmission')
    emission.inputs['Color'].default_value = mat.diffuse_color
    tree.links.new(emission.outputs[0], tree.nodes.get('Material Output').inputs['Surface'])
    mesh.materials.append(mat)
for poly, color in zip(mesh.polygons, paints):
    poly.material_index = color

def pose(name, t):
    def ease(a, b):
        u = min(1, max(0, (t-a)/(b-a)))
        return u*u*(3-2*u)
    def beat(a,b,c):
        return ease(a,b)-ease(b,c)

    reach = show = 1
    droop = sigh = 0
    swipe = scroll = tilt = blink = happy = sleepy = jaw = laugh = recoil = shrug = 0
    if name == 'Phone Out':
        reach = ease(1, 20)
        show = ease(6, 12)
        blink = beat(1, 4, 7)
    elif name == 'Phone Away':
        reach = 1-ease(1, 19)
        show = 1-ease(9, 15)
        blink = beat(9, 12, 15)
    elif name == 'Phone Swipe':
        swipe = beat(2, 8, 17)
        scroll = ease(5, 12)
    elif name == 'Phone Meh':
        sleepy = ease(3, 9)-ease(22, 30)
        shrug = beat(6, 12, 21)
        tilt = -.24*beat(5, 14, 30)
    elif name == 'Phone Laugh':
        happy = ease(2, 6)-ease(32, 40)
        laugh = happy*(.52+.48*sin((t-5)*pi/4))
        jaw = .73*laugh
        tilt = .22*happy
    elif name == 'Phone Depressed':
        # Stare, lower the screen, sink into a long sigh, then slowly recover.
        blink = beat(3, 5, 8)
        droop = ease(8, 27)-ease(44, 59)
        sigh = beat(25, 30, 42)
        sleepy = ease(8, 16)-ease(48, 58)
        jaw = .26*sigh
        tilt = -.14*droop
    elif name == 'Phone Cringe':
        recoil = ease(2, 8)-ease(26, 39)
        blink = recoil
        tilt = recoil*(.46+.08*sin(t*2.1))
        jaw = .28*recoil

    values = {}
    def bone(key, rotation=(0,0,0), location=(0,0,0), scale=(1,1,1)):
        for prop, v in [('rotation_euler',rotation),('location',location),('scale',scale)]:
            values[f'pose.bones["{key}"].{prop}'] = v

    bone('Chest', (0, .055*laugh+.11*recoil-.24*droop, 0), (0,0,.08*laugh+.08*shrug-.16*droop+.06*sigh))
    bone('Head', (tilt, -.39*reach+.86*laugh+.36*recoil+.09*swipe-.33*droop-.10*sigh, -.14*reach+.31*recoil))
    bone('Crest', (0,.27*reach-.52*laugh+.32*recoil+.53*droop,0))
    bone('Jaw', (0,-jaw,0))
    bone('Fan', (0,.07*shrug-.15*laugh+.25*droop,0))
    # Far wing supports the phone. The near wing flicks up the screen.
    bone('Wing.R', (0, -.48*reach+.20*recoil+.27*droop, 3.01*reach), (0,0,0), (1+.18*reach,1,1))
    bone('Wing.L', (0, -.23*reach-.49*swipe-.28*shrug-.25*laugh-1.08*recoil+1.04*droop,
                    -2.96*reach-.04*recoil+.45*droop), (0,.15*reach,.035*swipe), (1+.29*reach-.22*recoil-.51*droop,1,1))
    size = max(.001, show)
    pull = sin(pi*reach)
    bone('Phone', (-.18*reach, -.15*reach+.07*laugh-.78*pull-.36*droop, .66*reach),
         (-2.19*reach, .32*reach+.38*pull, .85*reach-.26*recoil-.64*pull-.40*droop), (size,)*3)
    offset = scroll if scroll < .5 else scroll-1
    bone('Feed', location=(0,0,.84*offset), scale=(1,1,max(.01,1-abs(offset)*2)))
    for side in ('L','R'):
        for key, value in [('Happy',happy),('Sleepy',sleepy),('Blink',blink)]:
            values[f'["{key}.{side}"]'] = (value,)
    return values

def key(curve, values):
    points = curve.keyframe_points
    points.clear()
    for i in ([0,len(values)-1] if min(values)==max(values) else range(len(values))):
        points.insert(i+1, values[i], options={'FAST'}).interpolation='LINEAR'
    curve.update()

# Keep the prop inside the torso on all other Actions, even when scrubbing.
for action in list(bpy.data.actions):
    curves = action.layers[0].strips[0].channelbags[0].fcurves
    for i in range(3):
        key(curves.new('pose.bones["Phone"].scale', index=i), [.001]*int(action.frame_range[1]))
        key(curves.new('pose.bones["Phone"].location', index=i), [0]*int(action.frame_range[1]))

for name, frames in lengths.items():
    action = bpy.data.actions['Idle'].copy()
    action.name = name
    action.use_fake_user = True
    action.frame_start, action.frame_end = 1, frames
    curves = action.layers[0].strips[0].channelbags[0].fcurves
    samples = [pose(name, i) for i in range(frames)]
    for path, vector in samples[0].items():
        for i in range(len(vector)):
            if not curves.find(path, index=i):
                curves.new(path, index=i)
    for curve in curves:
        path = curve.data_path
        default = 1 if path.endswith('.scale') else 0
        key(curve, [p[path][curve.array_index] if path in p else default for p in samples])
scene.frame_set(scene.frame_current)
