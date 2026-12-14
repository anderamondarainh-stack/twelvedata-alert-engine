import React from "react";
import { Composition } from "remotion";
import { Edit } from "./Edit";
import TL from "./timeline.json";

export const Root: React.FC = () => (
  <Composition
    id="Edit"
    component={Edit}
    durationInFrames={Math.round(TL.total * TL.fps)}
    fps={TL.fps}
    width={1920}
    height={1080}
  />
);
