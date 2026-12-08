# dmgbuild settings for Alcove's disk image window (see relayout.sh).
# The window is 660 × 400 points over background.tiff: Alcove sits in the
# niche on the left, the link to /Applications in the dashed arch on the right.
# Pass the app and the background: -D app=/path/Alcove.app -D background=…/background.tiff.
import os.path

app = defines["app"]  # noqa: F821 (dmgbuild provides defines)
app_name = os.path.basename(app)
background = defines["background"]  # noqa: F821

format = "ULMO"  # LZMA, the same as mygo's images
filesystem = "HFS+"
files = [app]
symlinks = {"Applications": "/Applications"}
icon = os.path.join(app, "Contents", "Resources", "AppIcon.icns")  # the volume icon

# The height counts the title bar (28 points) on top of the 400 of the background.
window_rect = ((200, 160), (660, 428))
default_view = "icon-view"
show_status_bar = False
show_tab_view = False
show_toolbar = False
show_pathbar = False
show_sidebar = False
icon_size = 112
text_size = 13
icon_locations = {
    app_name: (180, 196),
    "Applications": (480, 196),
}
# Hiding the .app extension with the Finder flag would break strict signature
# verification of the bundle, so the name shows as Finder shows it.
