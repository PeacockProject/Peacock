import bpy, math, os
from math import sin, cos, pi
from mathutils import Vector
s=bpy.data.scenes.new("Waddle • Actions")
bpy.context.window.scene=s
s.render.engine='CYCLES'
s.cycles.samples=6
s.cycles.use_denoising=False
s.cycles.max_bounces=2
s.render.film_transparent=True
s.render.resolution_x=288
s.render.resolution_y=240
s.render.resolution_percentage=100
s.render.fps=20
s.view_settings.view_transform='Standard'
s.world=bpy.data.worlds.new("Skylight")
s.world.color=(.45,.51,.68)
def place(o,parent,p):
    o.parent=parent
    o.location=p
    return o
def joint(name,parent,p):
    o=bpy.data.objects.new(name,None)
    s.collection.objects.link(o)
    o.empty_display_size=.12
    return place(o,parent,p)
def paint(name,h):
    m=bpy.data.materials.new(name)
    m.diffuse_color=tuple((int(h[i:i+2],16)/255)**2.2 for i in (0,2,4))+(1,)
    m.roughness=.38
    m.use_nodes=True
    tree=m.node_tree
    emission=tree.nodes.new("ShaderNodeEmission")
    emission.inputs["Color"].default_value=m.diffuse_color
    tree.links.new(emission.outputs[0],tree.nodes.get("Material Output").inputs["Surface"])
    return m
def oval(name,parent,p,r,m,taper=0):
    bpy.ops.mesh.primitive_uv_sphere_add(segments=32,ring_count=20)
    o=place(bpy.context.object,parent,p)
    o.name=name
    for v in o.data.vertices:
        v.co.x*=r[0]*(1+v.co.z*taper)
        v.co.y*=r[1]*(1+v.co.z*taper)
        v.co.z*=r[2]
    for f in o.data.polygons: f.use_smooth=True
    o.data.materials.append(m)
    return o
ivory=paint('Chalk','FFFEF6')
honey=paint('Umber','412C29')
orange=paint('Satsuma','FF922E')
rust=paint('Tangerine','E87522')
fog=paint('Down','E3E6E5')
soft=paint('Porcelain','F4F4EE')
def wire(name,parent,coords,r,m,loop=False):
    c=bpy.data.curves.new(name,'CURVE')
    c.dimensions='3D'
    c.resolution_u=12
    c.bevel_depth=r
    c.bevel_resolution=4
    c.use_fill_caps=True
    sp=c.splines.new('BEZIER')
    sp.bezier_points.add(len(coords)-1)
    sp.use_cyclic_u=loop
    for v,p in zip(sp.bezier_points,coords):
        v.co=p
        v.handle_left_type=v.handle_right_type='AUTO'
    c.materials.append(m)
    o=bpy.data.objects.new(name,c)
    s.collection.objects.link(o)
    return place(o,parent,(0,0,0))
def loft(name,parent,rings,m):
    verts=[]; faces=[]
    for j,(x,z,rx,ry) in enumerate(rings):
        for i in range(40):
            a=i*pi/20
            verts.append((x+rx*cos(a),ry*sin(a),z))
            if j:
                v=(j-1)*40+i
                w=(j-1)*40+(i+1)%40
                faces.append((v,w,w+40,v+40))
    mesh=bpy.data.meshes.new(name)
    mesh.from_pydata(verts,[],faces)
    mesh.materials.append(m)
    for p in mesh.polygons:p.use_smooth=True
    o=bpy.data.objects.new(name,mesh)
    s.collection.objects.link(o)
    o.modifiers.new('Silk','SUBSURF').levels=2
    return place(o,parent,(0,0,0))
root=joint('Pivot',None,(0,0,0))
body=joint('Breath',root,(0,0,1.55))
loft('Breast and neck',body,[(0,-.79,0,0),(-.13,-.73,.46,.39),(-.11,-.53,.85,.64),(-.14,-.13,1.02,.77),(-.25,.23,.98,.74),(-.51,.53,.72,.58),(-.79,.73,.44,.41),(-.91,.99,.305,.32),(-.88,1.26,.235,.25),(-.78,1.54,.23,.24),(-.78,1.82,.29,.27),(-.83,2,0,0)],ivory)
head=joint('Gaze',body,(-.81,0,1.65))
oval('Dome',head,(-.12,0,.14),(.57,.47,.49),ivory,-.08)
bill=oval('Bill',head,(-.74,0,.034),(.17,.175,.355),orange,.63)
bill.rotation_euler.y=1.26
crest=joint('Diadem',head,(.035,0,.54))
for i in range(4):
    a=(i-1.5)*.41+.32
    p=(.52*sin(a),.07*(i-1.5),.53*cos(a))
    wire('Crest',crest,[(0,0,0),(.43*p[0],p[1]*.5,p[2]*.54),p],.025,ivory)
    oval('Crown pearl',crest,p,(.088,)*3,ivory)
eyes=[]; wings=[]; legs=[]; toes=[]
pink=paint('Peach','FFAD94')
jaw=joint('Jaw',head,(-.61,0,.003))
lower=oval('Lower bill',jaw,(-.15,0,-.031),(.217,.135,.063),rust)
lower.rotation_euler.y=-.19
red=paint('Crush','FF405F')
gold=paint('Stardust','FFAB00')
white=paint('Flash','FFFFFF')
gags={'crush':['Heart'],'dizzy':['Spiral'],'starstruck':['Star'],'gasp':['Ring','White','Dot']}
symbols={part for parts in gags.values() for part in parts}
def badge(name,parent,points,material):
    data=bpy.data.meshes.new(name)
    data.from_pydata([(x,0,z) for x,z in points],[],[list(range(len(points)))])
    data.materials.append(material)
    obj=bpy.data.objects.new(name,data)
    s.collection.objects.link(obj)
    place(obj,parent,(0,0,0))
for side in [-1,1]:
    def sidepoint(x,y,z):return (x,y*side,z)
    mask=joint('Eyeliner',head,sidepoint(-.29,.423,.166))
    mask.rotation_euler.z=side*.27
    e=joint('Blink',mask,(-.028,side*.021,0))
    eyes.append(e)
    oval('Iris',e,(0,0,0),(.066,.039,.071),honey)
    oval('Brow',e,(0,side*.005,.135),(.1,.031,.022),honey)
    oval('Cheek',e,(.055,side*.008,-.112),(.089,.034,.043),pink)
    badge('Heart',e,[(.255*sin(t)**3,.016*(13*cos(t)-5*cos(2*t)-2*cos(3*t)-cos(4*t))+ .045)
                     for t in [i*pi/40 for i in range(80)]],red)
    badge('Star',e,[(r*sin(i*pi/5),r*cos(i*pi/5)) for i in range(10)
                    for r in [.29 if i%2==0 else .134]],gold)
    wire('Spiral',e,[(.25*t*cos(t*4.6*pi),0,.25*t*sin(t*4.6*pi))
                     for t in [i/32 for i in range(33)]],.026,honey)
    oval('Ring',e,(0,0,0),(.227,.068,.272),honey)
    oval('White',e,(0,side*.026,0),(.202,.069,.245),white)
    oval('Dot',e,(-.038,side*.10,.016),(.047,.022,.064),honey)
    leg=joint('Knee',root,sidepoint(-.2,.287,1.02))
    legs.append(leg)
    wire('Shank',leg,[(0,0,0),(.15,0,-.46),(-.115,0,-.925)],.072,orange if side==-1 else rust)
    toe=joint('Foot',leg,(-.115,0,-.94))
    toes.append(toe)
    oval('Toe',toe,(-.095,0,0),(.33,.16,.086),orange if side==-1 else rust)
    w=joint('Mantle',body,sidepoint(-.41,.52,.18))
    wings.append(w)
    blade=oval('Folded wing',w,(.59,0,-.18),(.54,.25,1.04),fog,-.39)
    blade.rotation_euler.y=1.91
tail=joint('Display',body,(.48,0,-.13))
for i in range(7):
    t=i/6
    angle=-.69+1.82*t
    length=1.94+.49*sin(pi*t)+.36*t
    v=Vector((cos(angle)*length,.42*cos(i*1.42),sin(angle)*length))
    feather=oval('Plume',tail,v*.5,(.275,.148,v.length*.505),soft if i%2 else ivory,.56)
    feather.rotation_euler=v.to_track_quat('Z','Y').to_euler()
def aim(o,p):
    o.rotation_euler=(Vector(p)-o.location).to_track_quat('-Z','Y').to_euler()
bpy.ops.object.camera_add(location=(-5,-14,6.5))
s.camera=bpy.context.object
aim(s.camera,(.1,0,2.12))
s.camera.data.type='ORTHO'
s.camera.data.ortho_scale=6.4
# Bake only the new construction scene into a skinned mesh.
bpy.context.view_layer.update()
controls={root:'Root',body:'Chest',head:'Head',crest:'Crest',tail:'Fan',jaw:'Jaw'}
for j,side in enumerate(['L','R']):
    controls[legs[j]]='Leg.'+side
    controls[toes[j]]='Foot.'+side
    controls[wings[j]]='Wing.'+side
    controls[eyes[j]]='Eye.'+side
sources=[o for o in s.objects if o!=s.camera]
rig=bpy.data.objects.new('Waddle controls',bpy.data.armatures.new('Waddle skeleton'))
s.collection.objects.link(rig)
bpy.context.view_layer.objects.active=rig
rig.select_set(True)
rig.data.display_type='OCTAHEDRAL'
bpy.ops.object.mode_set(mode='EDIT')
for obj,name in controls.items():
    bone=rig.data.edit_bones.new(name)
    bone.head=obj.matrix_world.translation
    bone.tail=bone.head+Vector((0,.12 if name.startswith('Eye') else .32,0))
    parent=obj.parent
    while parent and parent not in controls:parent=parent.parent
    if parent:bone.parent=rig.data.edit_bones[controls[parent]]
bpy.ops.object.mode_set(mode='OBJECT')
for bone in rig.pose.bones:bone.rotation_mode='XYZ'
deps=bpy.context.evaluated_depsgraph_get()
verts=[]; faces=[]; mids=[]; mats=[]; groups={}; features={}
for obj in sources:
    if obj.type not in {'CURVE','MESH'}: continue
    parent=obj.parent
    while parent not in controls:parent=parent.parent
    ev=obj.evaluated_get(deps)
    geo=ev.to_mesh()
    start=len(verts)
    mat=obj.data.materials[0]
    if mat not in mats:mats.append(mat)
    verts.extend(obj.matrix_world @ v.co for v in geo.vertices)
    faces.extend(tuple(start+i for i in f.vertices) for f in geo.polygons)
    mids.extend([mats.index(mat)]*len(geo.polygons))
    groups.setdefault(controls[parent],[]).extend(range(start,len(verts)))
    if parent in eyes:
        side='LR'[eyes.index(parent)]
        sign=-1 if side=='L' else 1
        part=obj.name.split('.')[0]
        features[side,part]=(start,[v.co.copy() for v in geo.vertices],obj.matrix_world.copy())
        if part in symbols:
            for i in range(start,len(verts)):
                verts[i]=parent.matrix_world @ Vector((0,-sign*.002,0))
        elif part!='Iris':
            for i in range(start,len(verts)):verts[i].y-=sign*.19
    ev.to_mesh_clear()
mesh=bpy.data.meshes.new('Waddle skin')
mesh.from_pydata(verts,[],faces)
for m in mats:mesh.materials.append(m)
mesh.polygons.foreach_set('material_index',mids)
mesh.update()
bird=bpy.data.objects.new('Waddle',mesh)
s.collection.objects.link(bird)
for label,indices in groups.items():
    bird.vertex_groups.new(name=label).add(indices,1,'REPLACE')
bird.parent=rig
bird.modifiers.new('Skeleton','ARMATURE').object=rig
bird.shape_key_add(name='Basis')
keys={}
for side,sign in zip('LR',[-1,1]):
    for label in ['Blink','Happy','Sleepy','Wide','Determined','Blush','Wink']:
        name=label+'.'+side
        key=keys[name]=bird.shape_key_add(name=name,from_mix=False)
        for part in ['Iris','Brow','Cheek']:
            start,points,matrix=features[side,part]
            for i,point in enumerate(points):
                x,y,z=point
                u=x/.066
                if part=='Iris':
                    if label in ('Happy','Sleepy','Wink','Blink'):
                        curve={'Happy':.087,'Sleepy':-.057,'Wink':.055,'Blink':0}[label]
                        x*=1.58
                        y+=sign*(.014-.014*u*u)
                        z=.29*z+curve*(.40-u*u)
                    elif label=='Wide':x*=1.36; z*=1.62
                    elif label=='Determined':z=.68*z+.33*x
                    else:continue
                elif part=='Brow' and label in ('Wide','Determined'):
                    z+=.045-x*x*3 if label=='Wide' else -.016+.43*x
                    y+=sign*(.004 if label=='Wide' else .021)
                elif part=='Cheek' and label=='Blush':
                    y+=sign*.012
                else:continue
                key.data[start+i].co=matrix @ Vector((x,y,z))
# Each symbol grows about the eye socket. Swap out the iris separately
# so the rest of the face never gets extrapolated beyond its sculpt.
rig['Expression %']=500.0
rig.id_properties_ui('Expression %').update(min=0.,max=500.,default=100.,description='100 = regular, 500 = maximum cartoon exaggeration')
def drive(key,channel,formula):
    driver=key.driver_add('value').driver
    for name,prop in [('power','Expression %'),('amount',channel)]:
        v=driver.variables.new()
        v.name=name
        v.targets[0].id=rig
        v.targets[0].data_path='["'+prop+'"]'
    driver.expression=formula
for label,key in keys.items():
    rig[label]=0.
    rig.id_properties_ui(label).update(min=0.,max=1.)
    drive(key,label,'amount*min(1,power/100)')
# Overshoot the silhouette of regular expressions above 100%, without
# extrapolating the blink through the eyelid or lifting the brows off the face.
for channel,base in keys.items():
    side=channel[-1]
    label=channel.split('.')[0]
    part='Cheek' if label=='Blush' else 'Iris'
    start,points,matrix=features[side,part]
    boost=bird.shape_key_add(name='Boost '+channel,from_mix=False)
    for i in range(start,start+len(points)):
        delta=base.data[i].co-matrix.translation
        delta.y=0
        boost.data[i].co=verts[i]+delta*(.54 if label=='Blush' else .77)
    drive(boost,channel,'amount*max(0,(power-100)/400)')
for label,parts in gags.items():
    rig[label]=0.
    rig.id_properties_ui(label).update(min=0.,max=1.)
    symbol=bird.shape_key_add(name=label.title(),from_mix=False)
    for side,sign in zip('LR',[-1,1]):
        for part in parts:
            start,points,matrix=features[side,part]
            for i,pt in enumerate(points):
                symbol.data[start+i].co=matrix @ pt+Vector((0,sign*.034,0))
    drive(symbol,label,'amount*power/500')
hide=bird.shape_key_add(name='Tuck iris',from_mix=False)
for side,sign in zip('LR',[-1,1]):
    start,points,matrix=features[side,'Iris']
    for i in range(len(points)):
        hide.data[start+i].co=matrix @ Vector((0,-sign*.04,0))
driver=hide.driver_add('value').driver
for prop in ['Expression %',*gags]:
    v=driver.variables.new()
    v.name='power' if prop=='Expression %' else prop
    v.targets[0].id=rig
    v.targets[0].data_path='["'+prop+'"]'
driver.expression='min(1,power/100)*max(crush,dizzy,starstruck,gasp)'
for obj in sources:bpy.data.objects.remove(obj,do_unlink=True)
# The editable actions live in the production blend, not in this mesh builder.
from pathlib import Path
library = Path(__file__).resolve().with_name("Waddle-Actions.blend")
with bpy.data.libraries.load(str(library)) as (src, dst):
    dst.actions = ['Idle', 'Waddle', 'Spin Start', 'Spin', 'Spin End', 'Turn', 'Bonk', 'Doze', 'Peek']
for action in dst.actions:
    action.use_fake_user = True
anim = rig.animation_data_create()
anim.action = dst.actions[0]
anim.action_slot = anim.action.slots[0]
s.frame_end = int(anim.action.frame_range[1])
s.frame_set(1)
bpy.ops.object.select_all(action='DESELECT')
bpy.context.view_layer.objects.active=rig
rig.select_set(True)
for area in bpy.context.screen.areas:
    if area.type=='VIEW_3D':
        v=area.spaces.active
        v.camera=s.camera
        v.region_3d.view_perspective='CAMERA'
        v.region_3d.view_camera_zoom=14
        v.overlay.show_overlays=False
        v.shading.type='SOLID'
        v.shading.color_type='MATERIAL'
        v.shading.light='FLAT'
        v.shading.show_object_outline=False
