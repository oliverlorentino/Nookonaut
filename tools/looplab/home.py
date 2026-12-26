"""Offline Blender fixtures. One camera per floor stop. No text labels."""
import bpy as b, math, os
from mathutils import Vector
from pathlib import Path
out=Path(os.environ['LAB'])/'views'
out.mkdir(exist_ok=True)
def material(name, hexcode):
    m=b.data.materials.new(name)
    m.diffuse_color=tuple((i/255)**2.2 for i in bytes.fromhex(hexcode))+(1,)
    return m
def create(loc,half,mat,shape='box',bevel=.005):
    if shape=='box':
        b.ops.mesh.primitive_cube_add(size=2,location=loc)
    elif shape=='cyl':
        b.ops.mesh.primitive_cylinder_add(vertices=64,radius=1,depth=2,location=loc)
    elif shape=='ring':
        b.ops.mesh.primitive_torus_add(major_radius=.034,minor_radius=.007,location=loc)
    else:
        b.ops.mesh.primitive_uv_sphere_add(location=loc)
    o=b.context.object
    o.scale=half
    o.data.materials.append(mat)
    b.ops.object.transform_apply(location=False,rotation=False,scale=True)
    if shape in ['box','cyl'] and bevel:
        mod=o.modifiers.new('edge','BEVEL')
        mod.width=bevel
        mod.segments=4
    else:
        for p in o.data.polygons: p.use_smooth=True
    return o
def mug(x,y,z,mat):
    create((x,y,z+.058),(.048,.048,.058),mat,'cyl',.009)
    create((x+.049,y,z+.063),(1,1.08,1),mat,'ring').rotation_euler.x=1.571
    create((x,y,z+.116),(.041,.041,.0003),dark,'cyl',0)
def book(x,y,z,m,rot):
    for h,t,c in [(.014,.012,paper),(.002,.002,m),(.028,.002,m)]:
        create((x,y,z+h),(.116,.075,t),c).rotation_euler.z=rot
    create((x+.075*math.sin(rot),y-.075*math.cos(rot),z+.015),(.116,.003,.015),m).rotation_euler.z=rot
def plant(x,y,z):
    create((x,y,z+.07),(.069,.069,.07),white,'cyl')
    for i in range(12):
        a=i*2.4
        o=create((x+.047*math.cos(a),y+.047*math.sin(a),z+.195+.03*math.sin(i)),(.029,.011,.107),green if i%2 else sage,'leaf')
        o.rotation_euler=(0,.3+.8*(i%3)/2,a)
for room in ['table','tv','shelf','start']:
    b.ops.wm.read_factory_settings(use_empty=True)
    scene=b.context.scene
    scene.render.engine='CYCLES'
    scene.cycles.samples=18
    scene.cycles.use_denoising=False
    scene.render.resolution_percentage=100
    scene.render.resolution_x,scene.render.resolution_y=800,480
    scene.render.image_settings.file_format='JPEG'
    scene.render.image_settings.quality=92
    scene.world=b.data.worlds.new('day')
    scene.world.color=(.52,.56,.62)
    scene.view_settings.view_transform='Standard'
    white,paper,wall,oak,wood,dark,blue,red,sage,green,sofa,gold=[material(str(i),col) for i,col in enumerate('fffaf0 ebe4ce e9e4db cda87d 80543b 24212b 0056e1 f06321 91b878 245841 397576 e7ab52'.split())]
    create((0,1,-.04),(4,4,.04),oak)
    create((0,1.1,1.45),(4,.04,1.45),wall)
    create((0,1.04,.045),(4,.02,.045),white)
    for i in range(-7,8):
        create((i*.2,0,.001),(.0007,1,.0002),wood)
    b.ops.object.light_add(type='AREA',location=(-1.25,-.8,2))
    light=b.context.object
    light.data.energy=74
    light.data.size=1.65
    b.ops.object.camera_add(location=(0,-.64,.21))
    cam=b.context.object
    scene.camera=cam
    cam.data.lens=30
    cam.rotation_euler=(Vector((0,.19,.31))-cam.location).to_track_quat('-Z','Y').to_euler()
    if room=='table':
        create((0,.85,.49),(1,.14,.34),sofa,bevel=.08)
        for x in [-.48,.48]:
            create((x,.62,.25),(.477,.245,.127),sofa,bevel=.055)
            create((x*.82,.58,.54),(.16,.085,.16),gold,bevel=.055).rotation_euler.y=.16
        create((0,.05,.007),(.89,.68,.007),paper)
        create((0,.12,.22),(.398,.231,.022),oak,bevel=.021)
        for x in [-.32,.32]:
            for y in [-.014,.255]:
                create((x,y,.11),(.024,.024,.11),wood,'cyl')
        book(-.15,.12,.242,red,.1)
        book(-.15,.12,.272,green,-.1)
        loc=(.128,.06,.242)
    elif room=='tv':
        create((0,.25,.138),(.74,.19,.138),wood)
        for x in [-.44,0,.44]:
            create((x,.056,.143),(.218,.012,.116),oak)
            create((x,.035,.177),(.034,.008,.005),dark)
        create((0,.385,.8),(.61,.03,.36),dark)
        create((0,.385,.365),(.05,.025,.09),dark)
        create((0,.31,.284),(.185,.075,.008),dark)
        plant(.375,.23,.276)
        create((.101,.14,.289),(.094,.032,.012),dark).rotation_euler.z=.12
        loc=(-.19,.145,.276)
    elif room=='shelf':
        for z in [.05,.24,.59,.95]:
            create((0,.28,z),(.452,.145,.014),oak)
        for x in [-.438,.438]:
            create((x,.28,.53),(.014,.144,.53),wood)
        for i in range(15):
            x=-.39+.054*i
            h=.054+.019*(i%3)
            create((x,.25,h+.064),(.025,.087,h),[paper,red,green,wood][i%4])
            create((x,.162,h+.078),(.021,.002,.004),white)
        plant(-.235,.25,.254)
        loc=(.175,.23,.254)
    else:
        create((0,.96,1),(.56,.04,1),wood)
        create((0,.55,.008),(.4,.23,.008),green)
        plant(-.56,.59,0)
        loc=None
    for v in ['empty','blue'] if loc else ['empty']:
        if v=='blue': mug(*loc,blue)
        elif room=='table': mug(.29,.19,.242,red)
        scene.render.filepath=str(out/f'{room}-{v}.jpg')
        b.ops.render.render(write_still=True)
