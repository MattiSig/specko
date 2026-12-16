"""Run python3 specko.py in a true-color UTF-8 terminal. Ctrl-C stops the crawl."""
import math
import shutil
import sys
import time

COLORS = ['111222','ffbf10','ff8800','ffe875','552472','c698ff','89ffba','19122d','fff7da']
RGB = [tuple(bytes.fromhex(c)) for c in COLORS]
W,H = 32,16

def sprite(frame):
    pixels = {}
    t = frame * math.pi / 6
    def point(x,y,c):
        pixels[round(x),round(y)] = c
    def line(x,y,a,b,c):
        for i in range(13):
            point(x+(a-x)*i/12,y+(b-y)*i/12,c)
    def mid(x):
        return 7.5 + .81*math.sin(t+(x-16)*.32)
    for x in range(12):
        y = mid(12)+(12-x)*.30*math.sin(t-.36*x+3.1)
        radius = [0,0,1,1,1,2,2,2,2,1,1,1][x]
        for j in range(-radius,radius+1):
            c = 5 if x<2 else 4 if x in (2,5,6,9,10) else 3 if j==-radius else 2 if j==radius else 1
            point(x,y+j,c)
    for x,d in [(13,-1),(22,1)]:
        for s in (-1,1):
            phase=t+(math.pi if d*s<0 else 0)
            step=2*math.cos(phase)
            foot=x+1+step
            fy=7.5+s*(6.1-.85*max(0,math.sin(phase)))
            elbow=x-d*1.6+step*.48
            ey=mid(x)+s*3.6
            line(x,mid(x)+s,elbow,ey,2)
            line(elbow,ey,foot,fy,1)
            for dx,dy in [(-1,1),(1,1),(2,0)]:
                point(foot+dx,fy+dy*s,6)
            point(foot,fy,3)
    for x in range(11,25):
        r=[1,1,2,2,2,3,3,3,3,2,2,2,1,1][x-11]
        for j in range(-r,r+1):
            point(x,mid(x)+j,3 if j==-r else 2 if j==r else 1)
    for x,j in [(12,0),(14,-1),(15,1),(17,-2),(17,-1),(18,1),(19,1),(20,-1),(22,0)]:
        point(x,mid(x)+j,4)
    for j,row in enumerate(('..3373.','1341783','14111111','11111113','11111113','14111111','1241782','..2272.')):
        for i,c in enumerate(row):
            if c!='.': point(24+i,4+j+round(.6*math.sin(t+2.6)),int(c))
    return pixels

def render(pixels,offset,width):
    def color(n,k):
        return f'\033[{n};2;%d;%d;%dm'%RGB[k] if k else f'\033[{n+1}m'
    rows=[]
    for y in range(0,H,2):
        row=[]
        for x in range(max(-offset,0),min(W,width-offset)):
            a,b=pixels.get((x,y)),pixels.get((x,y+1))
            row.append(color(38,a)+color(48,b)+('▀' if a else ' '))
        rows.append('\033[2K'+' '*max(0,offset)+''.join(row)+'\033[0m')
    return '\r\n'.join(rows)

def crawl():
    if not sys.stdout.isatty():
        sys.exit('Run in an interactive terminal.')
    cols,lines=shutil.get_terminal_size()
    if lines<10 or cols<34:
        sys.exit('Use a terminal at least 34 columns by 10 rows.')
    print('\033[?25l'+'\n'*7,end='')
    try:
        for i in range(cols+W):
            width=shutil.get_terminal_size().columns-1
            print('\033[7A\r'+render(sprite(i),min(width,i-W),width),end='',flush=True)
            time.sleep(.065)
    except KeyboardInterrupt:
        pass
    finally:
        print('\033[0m\033[?25h')
