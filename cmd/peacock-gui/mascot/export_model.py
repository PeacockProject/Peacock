"""Export the skinned model and bake Action-driven expression weights."""
import bpy
import json
import sys
from pathlib import Path

folder = Path(sys.argv[-1])
scene = bpy.context.scene
rig = next(obj for obj in scene.objects if obj.type == 'ARMATURE')
actions = bpy.data.actions
frames = {a.name: int(a.frame_range[1] - a.frame_range[0]) + 1 for a in actions}
fps = scene.render.fps / scene.render.fps_base

# The apps place the character in world space. Keep the Turn heading curve
# separately so Waddle can inherit the heading without a second Action.
for name in ('Turn', 'Bonk'):
    action = actions[name]
    curves = action.layers[0].strips[0].channelbags[0].fcurves
    yaw = next(c for c in curves if c.data_path == 'pose.bones["Root"].rotation_euler'
               and c.array_index == 2)
    if name == 'Turn':
        heading = [yaw.evaluate(action.frame_range[0] + i) for i in range(frames[name])]
    for point in yaw.keyframe_points:
        point.co.y = 0
    yaw.update()

# Keep only animated facial shapes in the runtime mesh. The authoring file
# retains every expression, including the 500% controls.
bird = next(obj for obj in scene.objects if obj.type == 'MESH' and obj.data.shape_keys)
keys = bird.data.shape_keys
used = set()
for action in actions:
    rig.animation_data.action = action
    rig.animation_data.action_slot = action.slots[0]
    for i in range(frames[action.name]):
        scene.frame_set(int(action.frame_range[0]) + i)
        used.update(key.name for key in keys.key_blocks if key.value != 0)
for key in reversed(list(keys.key_blocks)[1:]):
    if key.name not in used:
        key.driver_remove('value')
        bird.shape_key_remove(key)

rig.animation_data.action = actions['Idle']
rig.animation_data.action_slot = actions['Idle'].slots[0]
scene.frame_set(1)
metadata = dict(fps=fps, clips=frames, heading=heading)
(folder / 'waddleActions.json').write_text(json.dumps(metadata, indent=2) + '\n')
bpy.ops.export_scene.gltf(filepath=str(folder / 'waddle.glb'), export_format='GLB',
    export_normals=False, export_texcoords=False, export_morph_normal=False,
    export_anim_slide_to_zero=True, export_try_omit_sparse_sk=True)
