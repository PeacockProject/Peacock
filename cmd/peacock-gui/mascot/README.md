# Waddle

Edit the rig and Actions in `Waddle-Actions.blend` with Blender 5.3. Run
`python3 export.py` with Blender on PATH to update the GUI and, if checked
out alongside Peacock, installer-web. Commit the GLB and action metadata
together in each frontend.

The blend file is the source of truth. The scripts waddle.py, rps.py and
phone.py record earlier modeling and animation steps. They are not required
for export. The frontends control timing, placement and game state.
